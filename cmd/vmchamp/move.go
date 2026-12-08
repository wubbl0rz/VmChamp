package main

// vmchamp move: a project's directory to another path on this host, and
// what vmchamp keeps of it by that path (package fork's Rekey): its
// settings, rules, home and logs. start's takeover is the rescue after a
// plain mv: it offers the same for a project whose directory is gone.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// moveFlags is move's flag set and its --yes (-y).
func moveFlags() (*flag.FlagSet, *bool) {
	fl := newFlags("move")
	yes := fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "")
	return fl, yes
}

// moveCmd is vmchamp move [options] <name | dir> <new dir>.
func moveCmd(ctx context.Context, args []string) error {
	fl, yes := moveFlags()
	rest := parseInterspersed(fl, args)
	if len(rest) != 2 {
		commandError("move", "want the project and its new directory: vmchamp move <name | dir> <new dir>")
	}
	p, err := moveSource(ctx, rest[0])
	if err != nil {
		return err
	}
	newDir, err := filepath.Abs(rest[1])
	if err != nil {
		return err
	}
	engine.SetLockOwner("move " + p.Name)
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	_, err = moveProject(ctx, hostMoveEnv(ctx, task), p, newDir, *yes)
	return err
}

// moveSource is the project move's first argument names: a project by
// its machine's name (also one with saved settings only, whose
// directory is gone), or by its directory (also one that is gone).
func moveSource(ctx context.Context, arg string) (*project.Project, error) {
	if project.ValidName(arg) {
		if p := savedProject(arg); p != nil {
			return p, nil
		}
		if _, err := os.Stat(arg); err != nil {
			// A machine of that name (its directory gone or not).
			return target(ctx, arg)
		}
	}
	dir, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	return withSavedName(project.At(dir))
}

// savedProject is the project (with a directory) whose saved settings
// name its machine name, nil if none: for move and fork, which take
// a project that has no machine (yet, or any more) by its name too.
func savedProject(name string) *project.Project {
	for _, n := range savedNames() {
		if n.name == name && filepath.IsAbs(n.owner) && project.At(n.owner).Key() == strings.TrimSuffix(filepath.Base(n.path), project.SettingsExt) {
			p := project.At(n.owner)
			p.Name = n.name
			useSavedEngine(p)
			return p
		}
	}
	return nil
}

// moveEnv is what moveProject needs of the host beyond its files: the
// machines and the questions (tests replace them).
type moveEnv struct {
	out io.Writer
	// machine is p's own machine, nil if it has none.
	machine func(p *project.Project) (*engine.Machine, error)
	// remove stops p's bridge and removes its machine m.
	remove func(p *project.Project, m *engine.Machine) error
	// lock takes p's machine lock: no start or stop meanwhile.
	lock func(p *project.Project) (unlock func(), err error)
	// cleanup removes p's files that stay behind (its locks).
	cleanup     func(p *project.Project)
	interactive bool
	confirm     func(q string) (bool, error)
}

// hostMoveEnv is moveEnv of this host, its progress on task.
func hostMoveEnv(ctx context.Context, task *ui.Task) moveEnv {
	return moveEnv{
		out:     os.Stdout,
		machine: func(p *project.Project) (*engine.Machine, error) { return ownVM(ctx, p, task.Log()) },
		remove: func(p *project.Project, m *engine.Machine) error {
			task.Phase("removing the machine")
			stopBridge(task, p)
			return engine.BackendOf(m).Down(ctx, task.Log(), p.VM())
		},
		lock:        func(p *project.Project) (func(), error) { return lockMachine(ctx, task, p) },
		cleanup:     func(p *project.Project) { removeCacheFiles(task, p) },
		interactive: ui.Interactive(),
		confirm: func(q string) (bool, error) {
			defer task.Ask()()
			return ui.Confirm(ctx, stdin, os.Stdout, q, false)
		},
	}
}

// moveProject moves p to newDir (absolute): its directory, if it is
// still where p was (else the user moved it there already, and only
// vmchamp's files follow), and what vmchamp keeps of it by its path
// (fork.Rekey). It refuses a newDir that is there while the old one is
// too, a running machine, a newDir with a project of its own; a stopped
// machine is removed (its labels and mounts name the old path: the next
// start makes it anew), after asking unless yes. It returns the project
// at newDir, nil if nothing moved.
func moveProject(ctx context.Context, env moveEnv, p *project.Project, newDir string, yes bool) (*project.Project, error) {
	if p.Dir == "" {
		return nil, fmt.Errorf("%s is a scratch machine, it has no directory to move", p.Name)
	}
	newDir = filepath.Clean(newDir)
	if newDir == p.Dir {
		return nil, fmt.Errorf("%s is in %s already", p.Name, newDir)
	}
	oldThere, newThere := isDir(p.Dir), exists(newDir)
	moveDir := false
	switch {
	case oldThere && newThere:
		return nil, fmt.Errorf("%s is there already: move puts %s at a new path, never into a directory", newDir, p.Dir)
	case !oldThere && !newThere:
		return nil, fmt.Errorf("neither %s nor %s is there: nothing to move", p.Dir, newDir)
	case newThere && !isDir(newDir):
		return nil, fmt.Errorf("%s is not a directory", newDir)
	case oldThere:
		parent := filepath.Dir(newDir)
		if !isDir(parent) {
			return nil, fmt.Errorf("no directory %s to put %s in: make it first (mkdir -p %s)", parent, filepath.Base(newDir), shellWord(parent))
		}
		if strings.HasPrefix(newDir, p.Dir+string(filepath.Separator)) {
			return nil, fmt.Errorf("%s is inside %s", newDir, p.Dir)
		}
		if !fork.SameFS(p.Dir, parent) {
			return nil, fmt.Errorf("%s is on another filesystem than %s: mv it there yourself, then %s takes over the rest",
				parent, p.Dir, ui.Cyan("vmchamp move "+shellWord(p.Name)+" "+shellWord(newDir)))
		}
		moveDir = true
	}
	to := project.At(newDir)
	to.Name = p.Name
	unlock, err := env.lock(p)
	if err != nil {
		return nil, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	plan, err := fork.RekeyPlan(p, to)
	var conflict *fork.Conflict
	if errors.As(err, &conflict) {
		return nil, fmt.Errorf("%s has a project of its own already (its %s): %s removes it, or move %s elsewhere",
			newDir, strings.Join(takenWhats(conflict), ", "), ui.Cyan("vmchamp rm "+shellWord(newDir)), p.Name)
	}
	if err != nil {
		return nil, err
	}
	m, err := env.machine(p)
	var taken *takenError
	if errors.As(err, &taken) {
		// Another project's machine has the name: not p's to remove.
		m, err = nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot tell whether %s has a machine (%v); move removes a stopped one, so it needs the engine to answer", p.Name, err)
	}
	if m != nil && m.Running() {
		return nil, fmt.Errorf("%s is running: %s first", p.Name, ui.Cyan("vmchamp stop "+shellWord(p.Name)))
	}
	if len(plan) == 0 && m == nil && !moveDir {
		return nil, fmt.Errorf("no project %s here: no settings, rules, home or machine of it", p.Dir)
	}
	if m != nil && !yes {
		q := fmt.Sprintf("%s's machine (%s) knows it at %s and goes: the next start makes it anew, the home and /work stay, what else is installed in it is lost. Move it?", p.Name, m.State, p.Dir)
		if !env.interactive {
			return nil, fmt.Errorf("%s's machine (%s) would be removed and made anew at the next start; no terminal to ask: %s",
				p.Name, m.State, ui.Cyan("vmchamp move --yes "+shellWord(p.Name)+" "+shellWord(newDir)))
		}
		ok, err := env.confirm(q)
		if err != nil {
			return nil, err
		}
		if !ok {
			fmt.Fprintln(env.out, "nothing moved")
			return nil, nil
		}
	}
	if m != nil {
		if err := env.remove(p, m); err != nil {
			return nil, err
		}
	}
	if moveDir {
		if err := fork.MoveDir(p.Dir, newDir); err != nil {
			return nil, err
		}
	}
	moved, err := fork.Rekey(p, to, p.Name)
	if err != nil {
		if moveDir {
			if berr := fork.MoveDir(newDir, p.Dir); berr != nil {
				return nil, fmt.Errorf("%w; and the directory could not go back (%v): it is in %s now", err, berr, newDir)
			}
		}
		return nil, err
	}
	locked = false
	unlock()
	env.cleanup(p)
	if moveDir {
		moved = append([]string{"directory"}, moved...)
	}
	line := "moved " + p.Name + " to " + newDir
	if len(moved) > 0 {
		line += ui.Aside(strings.Join(moved, ", "))
	}
	fmt.Fprintln(env.out, line)
	if m != nil {
		ui.Hint(env.out, "its machine is gone, %s makes it anew", ui.Cyan("vmchamp start "+shellWord(newDir)))
	}
	return to, nil
}

// takenWhats are the whats of c, without where.
func takenWhats(c *fork.Conflict) []string {
	var out []string
	for _, t := range c.Taken {
		what, _, _ := strings.Cut(t, " /")
		out = append(out, what)
	}
	return out
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// goneProject is a project whose directory is gone: its name, where it
// was, and why it may only look gone ("" gone for sure).
type goneProject struct{ name, dir, doubt string }

// gone says it for the messages: "which is gone", or "which is not
// there" when it may only look gone (the doubt itself is not said: it
// is mostly a rare case, a drive not mounted).
func (c goneProject) gone() string {
	if c.doubt != "" {
		return "which is not there"
	}
	return "which is gone"
}

// mayOnlyLookGone is check.MayOnlyLookGone; tests replace it.
var mayOnlyLookGone = check.MayOnlyLookGone

// goneProjects are the projects with saved settings whose directory
// (another than dir) is not there. One that may only look gone (its
// drive not mounted, its parent left empty by the mv) is one too, with
// its doubt.
func goneProjects(dir string) []goneProject {
	var out []goneProject
	for _, n := range savedNames() {
		old := n.owner
		if !filepath.IsAbs(old) || old == dir ||
			project.At(old).Key() != strings.TrimSuffix(filepath.Base(n.path), project.SettingsExt) {
			continue
		}
		if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		out = append(out, goneProject{n.name, old, mayOnlyLookGone(old)})
	}
	return out
}

// takeoverCandidates are those of gone that start in dir (no project
// there yet) may take over: whose directory had dir's name (its last
// element). The name is the match: a project's files say nothing else
// of it that a mv keeps.
func takeoverCandidates(dir string, gone []goneProject) []goneProject {
	var out []goneProject
	for _, c := range gone {
		if filepath.Base(c.dir) == filepath.Base(dir) {
			out = append(out, c)
		}
	}
	return out
}

// renamedCandidates are those of gone that a mv in one directory may
// have renamed to dir: whose directory had dir's parent and a name like
// dir's (similarNames). An unrelated mkdir elsewhere matches none.
func renamedCandidates(dir string, gone []goneProject) []goneProject {
	var out []goneProject
	for _, c := range gone {
		if filepath.Dir(c.dir) == filepath.Dir(dir) && similarNames(filepath.Base(c.dir), filepath.Base(dir)) {
			out = append(out, c)
		}
	}
	return out
}

// takeover is start's question in a directory with no project yet (p):
// whether to take over a project whose directory is gone and had this
// one's name (takeoverCandidates), as vmchamp move does. Only with one
// such project (else a hint names vmchamp move); yes (start --yes) is the
// answer yes, without a terminal (nor yes) an error names --yes. With
// none of this name but exactly one gone project that a mv may have
// renamed to this one (renamedCandidates), a hint names it. It returns
// the project to start: the one taken over, or p.
func takeover(ctx context.Context, env moveEnv, p *project.Project, yes bool) (*project.Project, error) {
	if p.Dir == "" || hasSettings(p) {
		return p, nil
	}
	gone := goneProjects(p.Dir)
	moveHint := func(c goneProject) {
		ui.Hint(env.out, "%s was at %s, %s: %s takes it over here", c.name, c.dir, c.gone(),
			ui.Cyan("vmchamp move "+shellWord(c.name)+" "+shellWord(p.Dir)))
	}
	cands := takeoverCandidates(p.Dir, gone)
	if len(cands) == 0 {
		if renamed := renamedCandidates(p.Dir, gone); len(renamed) == 1 {
			moveHint(renamed[0])
		}
		return p, nil
	}
	if len(cands) > 1 {
		for _, c := range cands {
			moveHint(c)
		}
		return p, nil
	}
	c := cands[0]
	old := project.At(c.dir)
	old.Name = c.name
	if !yes {
		q := fmt.Sprintf("%s has no project yet, but %s was at %s, %s. Take it over here (its settings, rules and home; as vmchamp move %s %s)?",
			p.Dir, c.name, c.dir, c.gone(), shellWord(c.name), shellWord(p.Dir))
		if !env.interactive {
			return nil, wouldAsk("start", q, "--yes")
		}
		ok, err := env.confirm(q)
		if err != nil {
			return nil, err
		}
		if !ok {
			return p, nil
		}
	}
	to, err := moveProject(ctx, env, old, p.Dir, yes)
	if err != nil {
		return nil, err
	}
	if to == nil {
		// Not taken over (its machine's question): setup asks anew.
		return p, nil
	}
	return withSavedName(project.At(p.Dir))
}
