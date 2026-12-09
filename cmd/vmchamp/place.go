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

// checkPlace runs project.CheckPlace against projects with a machine (container
// ones only if their engine answers) and those with settings but no machine
// yet. Start runs it before reading settings and booting, setup before asking,
// a live network switch before netd reads the rules.
func checkPlace(ctx context.Context, p *project.Project) error {
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return err
	}
	others := placeOthers(p, ms)
	return project.CheckPlace(p, append(others, savedProjects(p, others)...))
}

// placeOthers skips directories this user cannot look into (another host
// user's on a shared engine, under a 0700 home): no project of this user can
// be in them, and they must not make every start fail.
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

// savedProjects adds projects with settings but no machine yet: their first
// start mounts their directory, so they count for nesting too. The directory
// comes from the settings file's first line (settingsOwner), trusted only
// when the file name carries that directory's hash; an edited comment or one
// with "?" for a control character names nothing.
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
			// Gone: a leftover, nothing to mount until it is back.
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

// realDir follows every symlink on the way: what a new machine mounts and
// records (engine.ProjectRealLabel).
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

// checkProjectReal refuses m when p's directory no longer resolves to where
// it did when m was made: m would mount a path the user did not choose now.
// Links that still lead to the same place are fine. Machines without the
// record (cloned, scratch) mount no project directory.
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

// gitNews reports what in p's mounted .git runs programs on the host and is
// new since the last start (hostgit), as one warning line plus the new record.
// With no record yet, existing hooks warn once. Not for cloned projects.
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

func gitNewsHint(p *project.Project) string {
	return fmt.Sprintf("a machine may have written them: ls -la %s; git -C %s config --local --list",
		shq.Word(filepath.Join(p.Dir, ".git", "hooks")), shq.Word(p.Dir))
}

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

// checkMountable refuses mount dirs with ":" in the path before a build:
// engines and the vm backend take volumes as host:guest strings.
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
// engine.CheckEngine: the homes dir first (created if missing), then the
// project's real dir unless scratch or clone. None if the homes dir fails.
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
