package main

// vmchamp move --relink [-m NAME]: the current directory takes over an
// orphan project whose directory was moved with a plain mv, like
// vmchamp move -m OLD NEWDIR. Without NAME the user picks from a list.

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func relinkCmd(ctx context.Context, name string, yes bool) error {
	cwd, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	ask := func(q string) (string, error) { return ui.Ask(ctx, stdin, os.Stdout, q, "none") }
	old, err := relinkChoose(os.Stdout, canAsk(), ask, cwd, name)
	if err != nil || old == nil {
		return err
	}
	useSavedEngine(old)
	engine.SetLockOwner("move " + old.Name)
	task := ui.NewTask(old.Name, time.Now())
	defer task.Stop()
	_, err = moveProject(ctx, hostMoveEnv(ctx, task), old, cwd, yes)
	return err
}

// relinkChoose returns the orphan cwd takes over: name, or one picked
// from a list (nil, nil: none picked). It refuses a cwd that is already
// a project, a name that is no orphan, and a missing name without a
// terminal.
func relinkChoose(out io.Writer, interactive bool, ask func(q string) (string, error), cwd, name string) (*project.Project, error) {
	if here := project.At(cwd); hasSettings(here) {
		here, _ = withSavedName(here)
		return nil, fmt.Errorf("%s is a project already (%s): --relink takes a project over into a directory that has none", cwd, here.Name)
	}
	orphans := goneProjects(cwd)
	slices.SortFunc(orphans, func(a, b goneProject) int { return strings.Compare(a.name, b.name) })
	if name != "" {
		if i := slices.IndexFunc(orphans, func(c goneProject) bool { return c.name == name }); i >= 0 {
			return orphanProject(orphans[i]), nil
		}
		if p := savedProject(name); p != nil {
			return nil, fmt.Errorf("%s is at %s, which is there: --relink takes over only a project whose directory is gone; %s moves it",
				name, p.Dir, ui.Cyan("vmchamp move"+machineOpt(name)+" NEWDIR"))
		}
		if len(orphans) == 0 {
			return nil, fmt.Errorf("%s is no project whose directory is gone; no project lost its directory", name)
		}
		return nil, fmt.Errorf("%s is no project whose directory is gone; these are: %s", name, orphanNames(orphans))
	}
	if len(orphans) == 0 {
		return nil, fmt.Errorf("no project lost its directory: nothing to take over")
	}
	q := fmt.Sprintf("%s: which one to take over in %s?", lostTheirDir(len(orphans)), cwd)
	if !interactive {
		return nil, wouldAsk("move --relink", q, "its NAME (vmchamp move --relink -m NAME), one of "+orphanNames(orphans))
	}
	fmt.Fprintln(out, lostTheirDir(len(orphans))+":")
	writeOrphans(out, orphans, time.Now())
	for {
		a, err := ask(fmt.Sprintf("Take which one over here, in %s? Number or name", cwd))
		if err != nil {
			return nil, err
		}
		if a == "none" {
			fmt.Fprintln(out, "nothing taken over")
			return nil, nil
		}
		if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= len(orphans) {
			return orphanProject(orphans[n-1]), nil
		}
		if i := slices.IndexFunc(orphans, func(c goneProject) bool { return c.name == a }); i >= 0 {
			return orphanProject(orphans[i]), nil
		}
		fmt.Fprintf(out, "    %s\n", ui.Dim(fmt.Sprintf("a number from 1 to %d, a name of the list, or none", len(orphans))))
	}
}

func orphanProject(c goneProject) *project.Project {
	p := project.At(c.dir)
	p.Name = c.name
	return p
}

func orphanNames(orphans []goneProject) string {
	home := homeDir()
	var out []string
	for _, c := range orphans {
		out = append(out, c.name+" (was at "+tildeHome(c.dir, home)+")")
	}
	return strings.Join(out, ", ")
}

// writeOrphans lists orphans numbered, with old dir, backend and last start.
func writeOrphans(w io.Writer, orphans []goneProject, now time.Time) {
	home := homeDir()
	var rows [][]string
	for i, c := range orphans {
		backend, last := orphanFacts(c, now)
		where := tildeHome(c.dir, home)
		if c.doubt != "" {
			where += ui.Aside("may only look gone: " + c.doubt)
		}
		rows = append(rows, []string{strconv.Itoa(i + 1), ui.Bold(c.name), backend, last, where})
	}
	ui.Table(w, []string{"", "name", "backend", "last start", "was at"}, rows, 0)
}

// orphanFacts are c's backend and its last start, taken from the newest
// of the files each start writes ("-" if unknown).
func orphanFacts(c goneProject, now time.Time) (backend, last string) {
	p := orphanProject(c)
	backend = "-"
	if path, err := p.SettingsFile(); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			backend = cmp.Or(settings.Peek(b, "backend"), "-")
		}
	}
	var newest time.Time
	for _, f := range []func() (string, error){p.BridgeLockFile, p.BridgeLogFile, p.BuildLogFile} {
		if path, err := f(); err == nil {
			if fi, err := os.Stat(path); err == nil && fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
		}
	}
	last = "-"
	if !newest.IsZero() {
		last = ui.AgoAt(newest, now)
	}
	return backend, last
}

func lostTheirDir(n int) string {
	if n == 1 {
		return "1 project lost its directory"
	}
	return fmt.Sprintf("%d projects lost their directory", n)
}

// orphanLine is added to move's usage error when there are orphans.
func orphanLine() string {
	n := len(goneProjects(""))
	if n == 0 {
		return ""
	}
	return lostTheirDir(n) + ": " + ui.Cyan("vmchamp move --relink")
}

// moveComplete completes move: options; -m's machine or directory (after
// --relink the orphans); the new directory.
func moveComplete(ctx context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, machineValueWord(cur)) }()
	relink := slices.Contains(prev, "--relink")
	if relink && (len(prev) > 0 && isMachineOpt(prev[len(prev)-1]) || machineValueWord(cur) != cur) {
		home := homeDir()
		orphans := goneProjects("")
		slices.SortFunc(orphans, func(a, b goneProject) int { return strings.Compare(a.name, b.name) })
		for _, c := range orphans {
			cs = append(cs, cand{c.name, "was at " + tildeHome(c.dir, home)})
		}
		return
	}
	words, _, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	prev = words[:len(words)-1]
	var pos []string
	for _, a := range prev {
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
		}
	}
	switch {
	case strings.HasPrefix(cur, "-"):
		fl, _, _, _ := moveFlags()
		fl.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" && !slices.Contains(prev, "--"+f.Name) {
				_, usage := flag.UnquoteUsage(f)
				cs = append(cs, cand{"--" + f.Name, usage})
			}
		})
		cs = append(cs, cand{"--help", "show help"})
	case !relink && len(pos) == 0:
		cs = pathCands(compDirs)
	}
}
