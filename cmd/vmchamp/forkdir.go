package main

// vmchamp fork DIR copies a project into a directory on this host, under a
// name of its own: fork's two ends in one process (fork.Local).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// forkDir is "vmchamp fork [-m NAME|DIR] [--name NEW] [--no-dir] DIR"; a
// scratch machine has no directory: "vmchamp fork -m NAME --name NEW".
// again is the command line with one more option.
func forkDir(ctx context.Context, o *forkOpts, to string, again func(string) string) error {
	p, err := forkProject(ctx, *o.machine)
	if err != nil {
		return err
	}
	switch {
	case p.Dir == "" && to != "":
		commandError("fork", "%s is a scratch machine, without a directory: vmchamp fork -m %s --name NEW", p.Name, p.Name)
	case p.Dir == "" && o.noDir:
		commandError("fork", "--no-dir: a scratch machine has no directory")
	case p.Dir != "" && to == "":
		commandError("fork", "name the directory of the copy, after the options")
	}
	dir, name := "", o.name
	if p.Dir != "" {
		if dir, err = filepath.Abs(to); err != nil {
			return err
		}
		if err := forkApart(p, dir); err != nil {
			return err
		}
		if name == "" {
			// As a new project there would be named.
			name = project.At(dir).Name
			if why := project.ReservedWhy(name); why != "" {
				return fmt.Errorf("%s: name the copy with --name NEW", why)
			}
		}
	}
	m, err := ownVM(ctx, p, io.Discard)
	if err := forkStopped(os.Stdout, p, m, err); err != nil {
		return err
	}
	src, err := forkSource(p, dir, o.noDir)
	if err != nil {
		return err
	}
	src.local = true
	src.rename(name)
	if !o.noDir {
		src.git = gitPending(ctx, p)
	}
	return forkLocal(ctx, src, func() error {
		target := tildePath(dir)
		if dir == "" {
			target = src.m.Name
		}
		src.show(os.Stdout, target)
		if !o.noDir && gitLinked(p.Dir) {
			ui.Problem(os.Stdout, ui.KindWarning, "the project is a git worktree: git in the copy would change the index and branch of this one",
				ui.Cyan("git worktree add "+shellWord(dir))+ui.Aside("then fork with --no-dir"))
		}
		if o.yes {
			return nil
		}
		if !canAsk() {
			return fmt.Errorf("no terminal to ask: %s", again("--yes"))
		}
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, "fork it?", false)
		if err == nil && !ok {
			err = errNotForked
		}
		return err
	})
}

// forkLocal copies src on this host, once confirm, asked after the checks,
// returns nil.
func forkLocal(ctx context.Context, src *forkSrc, confirm func() error) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var own error // of place or confirm, as it is
	var pl *fork.Place
	place := func(m *fork.Manifest) (*fork.Place, error) {
		ms, merr := forkMachines(ctx)()
		var err error
		pl, err = placeOf(m, fork.LocalHost, "here", home, func() ([]engine.Machine, error) { return ms, merr }, func(s *settings.Settings) {
			// The engine is this host's: the copy stays on it.
			s.Engine, s.EngineHost = src.s.Engine, src.s.EngineHost
			// Keys of the vmchamp agent are given to a machine by name.
			s.SSHKeys = nil
		})
		if err != nil {
			return nil, err
		}
		if own = forkCheckPlace(m, pl, ms); own != nil {
			return nil, own
		}
		if !m.Scratch {
			if own = checkMountable(project.At(pl.Dir), src.s.Clone); own != nil {
				return nil, own
			}
		}
		pl.Confirm = func(*fork.Plan) error {
			own = confirm()
			return own
		}
		return pl, nil
	}
	var task *ui.Task
	start, total := time.Now(), src.bytes()
	r, err := fork.Local(ctx, src.m, src.trees, version.String(), place, func(r fork.Reply) {
		start = time.Now() // not the time of the question
		task = ui.NewTask(src.m.Name, start)
		for _, n := range r.Notes {
			task.Print(func(w io.Writer) { fmt.Fprintln(w, forkNote(fork.LocalHost, n)) })
		}
		if len(src.m.Parts) > 0 {
			task.Phase("copying")
		}
	}, func(n int64) {
		if task != nil {
			task.Detail(ui.Bytes(n) + " of " + ui.Bytes(total))
		}
	})
	if task != nil {
		task.Stop()
	}
	if errors.Is(own, errNotForked) {
		fmt.Println(errNotForked)
		return nil
	}
	if own != nil {
		return own
	}
	var re *fork.RemoteError
	if errors.As(err, &re) && re.Fix != "" {
		return fmt.Errorf("%s: %s", re.Msg, ui.Cyan(re.Fix))
	}
	if err != nil {
		return err
	}
	forkRemote(ctx, src.m, pl)
	src.localDone(os.Stdout, r.Dir, time.Since(start))
	return nil
}

// localDone prints the result of a copy on this host, in dir ("" scratch).
func (f *forkSrc) localDone(w io.Writer, dir string, took time.Duration) {
	line, opt := "forked "+f.was, machineOpt(f.m.Name)
	startCmd := "vmchamp scratch" + opt
	if dir != "" {
		line, opt = line+" to "+tildePath(dir), machineOpt(dir)
		startCmd = "vmchamp start" + opt
	}
	fmt.Fprintln(w, line+f.as()+ui.Aside(ui.Bytes(f.bytes())+" in "+ui.Dur(took)))
	ui.Hint(w, "%s builds the machine", ui.Cyan(startCmd))
	if left := f.leftOut(); left != "" {
		ui.Hint(w, "%s left out: set them up in the copy again", left)
	}
	if l := f.logins(); len(l) > 0 {
		ui.Hint(w, "the logins (%s) stay in %s: log in again in the copy", strings.Join(l, " and "), f.was)
	}
}

// forkApart refuses dir for a copy of p in p's directory or home, or
// around them: a machine writes there.
func forkApart(p *project.Project, dir string) error {
	if dir == p.Dir {
		return fmt.Errorf("%s is the project directory of %s itself: name another one for the copy", tildePath(dir), p.Name)
	}
	trees := []struct{ what, path string }{{"the project directory of " + p.Name, p.Dir}}
	if home, err := p.HomeDir(); err == nil {
		trees = append(trees, struct{ what, path string }{"the home of " + p.Name, home})
	}
	for _, t := range trees {
		in, _, err := project.LookedUpIn(dir, []string{t.path})
		if err != nil {
			return err
		}
		if in != "" {
			return fmt.Errorf("%s lies in %s (%s): name a directory outside for the copy", tildePath(dir), tildePath(t.path), t.what)
		}
		around, _, err := project.LookedUpIn(t.path, []string{dir})
		if err != nil {
			return err
		}
		if around != "" {
			return fmt.Errorf("%s holds %s (%s): name a directory outside for the copy", tildePath(dir), tildePath(t.path), t.what)
		}
	}
	return nil
}

// gitLinked tells whether dir's .git is a file that names a repo elsewhere
// (a worktree, a submodule): a copy of it uses that same repo.
func gitLinked(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && fi.Mode().IsRegular()
}

// forkRemote points the remote vmchamp of a cloned project's copy at the
// copy's machine: it came with .git and names the source's, where the
// user's git push vmchamp would go until the first start. A failure is
// left to that start, which sets it too.
func forkRemote(ctx context.Context, m *fork.Manifest, pl *fork.Place) {
	if m == nil || pl == nil || m.Scratch || m.NoDir || gitLinked(pl.Dir) {
		return
	}
	p := project.At(pl.Dir)
	p.Name = m.Name
	if !cloned(p) {
		return
	}
	if _, err := hostGit(ctx, p, "", "remote", "get-url", remoteName); err == nil {
		ensureRemote(ctx, p)
	}
}

// forkComplete completes fork: options; -m's machine; the file of --save,
// --from and --vmchamp, nothing for --name; the directory of the copy, not
// of a HOST:.
func forkComplete(ctx context.Context, w io.Writer, words []string) {
	words, _, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	_, fl := forkFlags()
	var pos, given []string
	value := "" // the option whose value the next word is
	for _, a := range prev {
		switch name, _, eq := strings.Cut(strings.TrimLeft(a, "-"), "="); {
		case value != "":
			value = ""
		case strings.HasPrefix(a, "-"):
			if f := fl.Lookup(name); f != nil && !isBool(f) && !eq {
				value = name
			}
			given = append(given, name)
		default:
			pos = append(pos, a)
		}
	}
	switch {
	case value == "name":
	case value != "":
		cs = pathCands(compKeyFiles)
	case strings.HasPrefix(cur, "-"):
		fl.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" && !slices.Contains(given, f.Name) {
				_, usage := flag.UnquoteUsage(f)
				cs = append(cs, cand{"--" + f.Name, usage})
			}
		})
		cs = append(cs, cand{"--help", "show help"})
	case len(pos) == 0 && !slices.Contains(given, "save") && !isHostTarget(cur):
		cs = pathCands(compDirs)
	}
}
