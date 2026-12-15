package main

// vmchamp move moves a project's directory to another path on this host,
// together with what vmchamp keys by that path (fork.Rekey): settings,
// rules, home and logs. move --relink (relink.go) is the rescue after a
// plain mv: the current directory takes over a project whose directory is gone.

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

func moveFlags() (fl *flag.FlagSet, yes, relink *bool, machine *string) {
	fl = newFlags("move")
	yes = fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "")
	relink = fl.Bool("relink", false, "take over a project whose directory is gone, here")
	machine = machineFlag(fl)
	return fl, yes, relink, machine
}

// moveCmd is "vmchamp move [options] [-m NAME|DIR] NEWDIR" and
// "vmchamp move --relink [-m NAME]" (relinkCmd).
func moveCmd(ctx context.Context, args []string) error {
	fl, yes, relink, machine := moveFlags()
	rest := parseInterspersed(fl, args)
	if *relink {
		if len(rest) > 0 {
			if project.ValidName(rest[0]) {
				commandError("move", "%s: the machine goes with -m: vmchamp move --relink -m %s", rest[0], rest[0])
			}
			commandError("move", "unexpected arguments %q: vmchamp move --relink [-m NAME]", rest)
		}
		return relinkCmd(ctx, *machine, *yes)
	}
	if len(rest) == 2 {
		oldMachineArg(ctx, "move", rest[0], rest[1:])
	}
	if len(rest) != 1 {
		// Besides the usage error, point to relink if projects lost their
		// directory.
		ui.Problem(os.Stderr, ui.KindError, "want the new directory: vmchamp move [-m NAME|DIR] NEWDIR", "vmchamp move --help")
		if line := orphanLine(); len(rest) == 0 && line != "" {
			fmt.Fprintln(os.Stderr, line)
		}
		os.Exit(2)
	}
	p, err := moveSource(ctx, *machine)
	if err != nil {
		return err
	}
	newDir, err := filepath.Abs(rest[0])
	if err != nil {
		return err
	}
	engine.SetLockOwner("move " + p.Name)
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	_, err = moveProject(ctx, hostMoveEnv(ctx, task), p, newDir, *yes)
	return err
}

// moveSource resolves move's -m: a machine name (also one with only saved
// settings) or a directory (also one that is gone); "": the current
// directory's project.
func moveSource(ctx context.Context, arg string) (*project.Project, error) {
	if arg == "" {
		return target(ctx, "")
	}
	if project.ValidName(arg) {
		if p := savedProject(arg); p != nil {
			return p, nil
		}
		if _, err := os.Stat(arg); err != nil {
			return target(ctx, arg)
		}
	}
	dir, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	return withSavedName(project.At(dir))
}

// savedProject is the project whose saved settings carry name, or nil; move
// and fork accept a project without a machine by name too.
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

// moveEnv is what moveProject needs of the host beyond files; tests replace it.
type moveEnv struct {
	out io.Writer
	// machine is p's own machine, nil if none.
	machine func(p *project.Project) (*engine.Machine, error)
	// remove stops p's bridge and removes its machine m.
	remove func(p *project.Project, m *engine.Machine) error
	// lock takes p's machine lock: no start or stop meanwhile.
	lock func(p *project.Project) (unlock func(), err error)
	// cleanup removes p's leftover files (its locks).
	cleanup     func(p *project.Project)
	interactive bool
	confirm     func(q string) (bool, error)
}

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
		interactive: canAsk(),
		confirm: func(q string) (bool, error) {
			defer task.Ask()()
			return ui.Confirm(ctx, stdin, os.Stdout, q, false)
		},
	}
}

// moveProject moves p's directory to newDir (absolute) if it is still at
// the old place (else the user already moved it and only vmchamp's files
// follow), and rekeys vmchamp's data (fork.Rekey). It refuses if both old
// and new exist, if the machine runs, or if newDir has its own project. A
// stopped machine is removed after asking unless yes, since its labels and
// mounts name the old path. It returns the project at newDir, nil if
// nothing moved.
func moveProject(ctx context.Context, env moveEnv, p *project.Project, newDir string, yes bool) (*project.Project, error) {
	if p.Dir == "" {
		return nil, fmt.Errorf("%s is a scratch machine, it has no directory to move", p.Name)
	}
	newDir = filepath.Clean(newDir)
	if newDir == p.Dir {
		return nil, fmt.Errorf("%s is in %s already", p.Name, tildePath(newDir))
	}
	oldThere, newThere := isDir(p.Dir), exists(newDir)
	moveDir := false
	switch {
	case oldThere && newThere:
		return nil, fmt.Errorf("%s exists: move needs a path that is not there yet", tildePath(newDir))
	case !oldThere && !newThere:
		return nil, fmt.Errorf("neither %s nor %s is there: nothing to move", tildePath(p.Dir), tildePath(newDir))
	case newThere && !isDir(newDir):
		return nil, fmt.Errorf("%s is not a directory", newDir)
	case oldThere:
		parent := filepath.Dir(newDir)
		if !isDir(parent) {
			return nil, fmt.Errorf("no directory %s to put %s in", tildePath(parent), filepath.Base(newDir))
		}
		if strings.HasPrefix(newDir, p.Dir+string(filepath.Separator)) {
			return nil, fmt.Errorf("cannot move %s into itself (%s)", tildePath(p.Dir), tildePath(newDir))
		}
		if !fork.SameFS(p.Dir, parent) {
			return nil, fmt.Errorf("%s is on another filesystem than %s: mv it there yourself, then %s takes over the rest",
				parent, p.Dir, ui.Cyan("vmchamp move"+machineOpt(p.Name)+" "+shellWord(newDir)))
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
		return nil, fmt.Errorf("%s has a project of its own already (its %s): move %s elsewhere, or remove that one: %s",
			tildePath(newDir), strings.Join(takenWhats(conflict), ", "), p.Name, ui.Cyan("vmchamp rm"+machineOpt(newDir)))
	}
	if err != nil {
		return nil, err
	}
	m, err := env.machine(p)
	var taken *takenError
	if errors.As(err, &taken) {
		// The name belongs to another project's machine: not p's to remove.
		m, err = nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot tell whether %s has a machine (%v); move removes a stopped one, so it needs the engine to answer", p.Name, err)
	}
	if m != nil && m.Alive() {
		return nil, fmt.Errorf("%s is %s: %s first", p.Name, m.State, ui.Cyan("vmchamp stop"+machineOpt(p.Name)))
	}
	if len(plan) == 0 && m == nil && !moveDir {
		return nil, fmt.Errorf("%s is no vmchamp project: no settings, rules, home or machine", tildePath(p.Dir))
	}
	if m != nil && !yes {
		q := fmt.Sprintf("Move %s? Its machine goes, and the next start makes it anew: the home and /work stay, what else is installed in it is lost.", p.Name)
		if !env.interactive {
			return nil, fmt.Errorf("%s's machine would be removed and made anew at the next start, and there is no terminal to ask: %s",
				p.Name, ui.Cyan("vmchamp move --yes"+machineOpt(p.Name)+" "+shellWord(newDir)))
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
	line := "moved " + p.Name + " to " + tildePath(newDir)
	if len(moved) > 0 {
		line += ui.Aside(strings.Join(moved, ", "))
	}
	fmt.Fprintln(env.out, line)
	if m != nil {
		ui.Hint(env.out, "its machine is gone: %s makes it anew", ui.Cyan("vmchamp start"+hereOpt(to)))
	}
	return to, nil
}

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

// goneProject is a project whose directory is gone; doubt says why it may
// only look gone ("": surely gone).
type goneProject struct{ name, dir, doubt string }

// gone is "which is gone", or "which is not there" when it may only look
// gone (the doubt itself, usually an unmounted drive, is not shown).
func (c goneProject) gone() string {
	if c.doubt != "" {
		return "which is not there"
	}
	return "which is gone"
}

// mayOnlyLookGone is replaced by tests.
var mayOnlyLookGone = check.MayOnlyLookGone

// goneProjects are projects with saved settings whose directory (other
// than dir) is missing, including ones that may only look gone (drive not
// mounted, parent left empty by mv), with their doubt.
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
