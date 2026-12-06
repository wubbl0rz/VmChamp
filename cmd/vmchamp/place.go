package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// checkPlace is project.CheckPlace for p with the other projects that
// have a machine (on any backend; container machines only when their
// engine answers: one that does not runs none), and those that have
// settings but no machine yet (savedProjects). Start runs it before it
// reads p's settings and before any boot, setup before it asks, a live
// network switch before netd reads the rules.
func checkPlace(ctx context.Context, p *project.Project) error {
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return err
	}
	others := placeOthers(p, ms)
	return project.CheckPlace(p, append(others, savedProjects(p, others)...))
}

// placeOthers are the projects of the machines ms but p's, for
// CheckPlace. A directory this user may not even look at (permission
// denied on the way: another host user's, on a shared engine, under a
// home of 0700) is left out: no project of this user can be in it or
// reach the host through it, and it must not make every start fail.
func placeOthers(p *project.Project, ms []engine.Machine) []project.Other {
	var others []project.Other
	for _, m := range ms {
		d := m.Labels[engine.ProjectLabel]
		if d == "" || d == p.Dir || project.NotOurs(d) {
			continue
		}
		others = append(others, project.Other{Dir: d, Name: project.NameOf(m.Name)})
	}
	return others
}

// savedProjects are the projects other than p and those of others that
// have settings (project.SettingsDir) but no machine yet: their first
// start mounts their directory, so no project may lie in one or hold
// one either (nested projects). The directory is the one the settings
// file names in its first line (settingsOwner), taken only where the
// file is that directory's own settings file (its name has the
// directory's hash): a comment changed by hand, or one with "?" for a
// control character, names nothing.
func savedProjects(p *project.Project, others []project.Other) []project.Other {
	seen := map[string]bool{p.Dir: true}
	for _, o := range others {
		seen[o.Dir] = true
	}
	var out []project.Other
	for _, n := range savedNames() {
		dir := n.owner
		if !filepath.IsAbs(dir) || seen[dir] {
			continue
		}
		if _, err := os.Lstat(dir); err != nil {
			// Gone: a leftover (vmchamp rm --leftovers), nothing to mount
			// until it is there again, and then it counts.
			continue
		}
		if own, err := project.At(dir).SettingsFile(); err != nil || own != n.path {
			continue
		}
		seen[dir] = true
		out = append(out, project.Other{Dir: dir, Name: n.name, Saved: true})
	}
	return out
}

// realDir is dir with every symlink on the way followed: what a new
// machine mounts and records (engine.ProjectRealLabel). A ":" there is
// no volume either (checkMountable for the path itself).
func realDir(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if strings.Contains(real, ":") {
		return "", fmt.Errorf("%s leads to %s, which has a \":\" in its path: no machine can mount it; rename it", dir, real)
	}
	return real, nil
}

// checkProjectReal refuses p's machine m when p's directory no longer
// leads where it did when m was made (a symlink on the way changed):
// m mounts the recorded real path, which the user did not choose now.
// The user's own links stay allowed as long as they lead to the same
// place. Machines without the record (cloned, scratch) mount no project
// directory.
func checkProjectReal(p *project.Project, m *engine.Machine) error {
	if m == nil || p.Dir == "" {
		return nil
	}
	rec := m.Labels[engine.ProjectRealLabel]
	if rec == "" {
		return nil
	}
	real, err := filepath.EvalSymlinks(p.Dir)
	if err != nil {
		return fmt.Errorf("the project directory %s: %w", p.Dir, err)
	}
	if real != rec {
		return fmt.Errorf("the project directory %s now leads to %s, but its machine was made for %s (a symlink on the way changed): refused, put the link back; if you moved the project yourself, make the machine anew (vmchamp rm %s, then vmchamp start)", p.Dir, real, rec, p.Name)
	}
	return nil
}

// gitNews is what in the .git of p's mounted project runs programs on the
// host and is new since the last start recorded it (hostgit.Seen,
// Changed), as one warning line ("" for none) and the current record.
// The first time (no record) all of it is new: hooks that exist warn
// once. Not for a cloned project (its .git is never mounted).
func gitNews(ctx context.Context, p *project.Project) (warning string, seen []string, path string) {
	path, err := p.GitSeenFile()
	if err != nil || p.Dir == "" {
		return "", nil, ""
	}
	seen, err = hostgit.Seen(ctx, p.Dir)
	if err != nil {
		return "", nil, ""
	}
	prev, _, _ := hostgit.LoadSeen(path)
	news := hostgit.Changed(prev, seen)
	if len(news) == 0 {
		return "", seen, path
	}
	if len(news) > 4 {
		news = append(news[:4:4], fmt.Sprintf("%d more", len(news)-4))
	}
	since := "new since the last start"
	if prev == nil {
		since = "not seen before"
	}
	return fmt.Sprintf(".git has hooks or settings that git on the host runs, %s: %s", since, strings.Join(news, ", ")), seen, path
}

// gitNewsHint is how to look at what gitNews names.
func gitNewsHint(p *project.Project) string {
	return fmt.Sprintf("a machine may have written them: ls -la %s; git -C %s config --local --list",
		shq.Word(filepath.Join(p.Dir, ".git", "hooks")), shq.Word(p.Dir))
}

// warnGitNews is gitNews at start: the warning on w, the record saved.
func warnGitNews(ctx context.Context, w io.Writer, p *project.Project) {
	msg, seen, path := gitNews(ctx, p)
	if msg != "" {
		ui.Warn(w, "%s: %s (%s)", p.Name, msg, gitNewsHint(p))
	}
	if path != "" {
		if old, ok, _ := hostgit.LoadSeen(path); !ok || !slices.Equal(old, seen) {
			fsutil.WriteFile(path, hostgit.SeenData(seen), 0o600)
		}
	}
}

// checkMountable refuses, before a build, the dirs p's machine would
// mount (its project directory unless cloned, its home) when one has a
// ":" in its path: volumes are host:guest strings to the engines and to
// vmchamp's own vm backend, which would cut the path there.
func checkMountable(p *project.Project, clone bool) error {
	home, err := p.HomeDir()
	if err != nil {
		return err
	}
	if strings.Contains(home, ":") {
		return fmt.Errorf("the machine's home %s has a \":\" in its path, which no machine can mount: move vmchamp's data dir (XDG_DATA_HOME or VMCHAMP_DIR) to a path without one", home)
	}
	if p.Dir != "" && !clone && strings.Contains(p.Dir, ":") {
		return fmt.Errorf("the project directory %s has a \":\" in its path, which no machine can mount at /work: rename it (or turn clone on in vmchamp setup: then it is not mounted)", p.Dir)
	}
	return nil
}

// machineDirs are the host dirs a container machine of p mounts, for
// engine.CheckEngine: vmchamp's dir of the homes first (made if
// missing), then the project's real dir unless the machine has none of
// it (scratch, clone). None if the homes' dir cannot be made.
func machineDirs(p *project.Project, s *settings.Settings) []string {
	home, err := p.HomeDir()
	if err != nil {
		return nil
	}
	homes := filepath.Dir(home)
	if err := os.MkdirAll(homes, 0o700); err != nil {
		return nil
	}
	if homes, err = realDir(homes); err != nil {
		return nil
	}
	dirs := []string{homes}
	if p.Dir != "" && !s.Clone {
		if real, err := realDir(p.Dir); err == nil {
			dirs = append(dirs, real)
		}
	}
	return dirs
}
