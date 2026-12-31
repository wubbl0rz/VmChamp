package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// confirmRm asks once before rm removes p if it is not the current
// directory's project, is a scratch machine, has a machine or a home kept on
// the host. It returns whether to go on and the home to delete ("" for none).
// yes: rm --yes.
func confirmRm(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, yes bool) (bool, string, error) {
	home := keptHome(p)
	if m == nil && home == "" && otherProject(p) == "" {
		return true, "", nil
	}
	if yes {
		return true, home, nil
	}
	q := rmQuestion(p, m, home != "", otherProject(p) != "")
	if !canAsk() {
		return false, "", wouldAsk(q, "--yes")
	}
	defer t.Ask()()
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, false)
	if !ok {
		home = ""
	}
	return ok, home, err
}

// rmQuestion is rm's one-line question: "Remove app (stopped, home too)?", a
// scratch machine as "scratch NAME", another directory's project with its
// directory; what stays without a kept home.
func rmQuestion(p *project.Project, m *engine.Machine, home, other bool) string {
	name := p.Name
	switch {
	case p.Dir == "" && !strings.HasPrefix(p.Name, "scratch"):
		name = "scratch " + p.Name
	case other:
		name += " in " + tildePath(p.Dir)
	}
	var how []string
	switch {
	case m == nil:
	case m.Running():
		how = append(how, "running: sessions end")
	case m.Halted():
		how = append(how, m.State)
	default:
		how = append(how, "stopped")
	}
	switch {
	case home && m == nil:
		how = append(how, "its home")
	case home:
		how = append(how, "home too")
	case m != nil && p.Dir == "":
		how = append(how, "nothing stays")
	case m != nil:
		how = append(how, "only /work stays")
	}
	if len(how) == 0 {
		return "Remove " + ui.Clean(name) + "?"
	}
	return "Remove " + ui.Clean(name) + " (" + strings.Join(how, ", ") + ")?"
}

// tildePath is path with the user's home dir as ~.
func tildePath(path string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" && h != "/" {
		if path == h {
			return "~"
		}
		if rest, ok := strings.CutPrefix(path, h+"/"); ok {
			return "~/" + rest
		}
	}
	return path
}

// tildeWord is path as one shell word, with the user's home dir as ~
// (left unquoted, so the shell expands it): ~/'a b'.
func tildeWord(path string) string {
	t := tildePath(path)
	if t == "~" {
		return t
	}
	if rest, ok := strings.CutPrefix(t, "~/"); ok {
		return "~/" + shq.Word(rest)
	}
	return shq.Word(path)
}

// result is rm's final line; kept is the home it kept, if any.
func result(p *project.Project, removed []string, kept string) string {
	line := "removed " + strings.Join(removed, ", ")
	if len(removed) == 0 {
		line = "nothing removed" + ui.Aside(p.Name+" has no machine")
	}
	if kept != "" {
		line += " " + ui.Dim("· home kept in "+tildePath(kept))
	}
	return line
}

// sizeOf is " (1.4 GiB)" for result lines, "" if measuring failed.
func sizeOf(n int64, err error) string {
	if err != nil {
		return ""
	}
	return " (" + ui.Bytes(n) + ")"
}

// counted is "unused vm base disk" for one, "2 unused vm base disks" for more.
func counted(n int, s string) string {
	if n == 1 {
		return s
	}
	return fmt.Sprintf("%d %s", n, plural(n, s))
}

// machineUsage and homeUsage measure what rm frees, before it removes it;
// seams for tests.
var (
	machineUsage = engine.MachineUsage
	homeUsage    = func(ctx context.Context, dir string) (int64, error) {
		ctx, cancel := context.WithTimeout(ctx, engine.TreeSizeTimeout)
		defer cancel()
		n, err := engine.TreeSize(ctx, dir)
		if _, serr := os.Lstat(dir + project.NixDiskExt); err != nil || serr != nil {
			return n, err
		}
		disk, err := engine.TreeSize(ctx, dir+project.NixDiskExt)
		return n + disk, err
	}
)

func rmFlags() (fl *flag.FlagSet, all, leftovers, force, yes *bool, machines *machineList) {
	fl = newFlags("rm")
	machines = machinesFlag(fl)
	all = fl.Bool("all", false, "remove every project that has no machine left")
	leftovers = fl.Bool("leftovers", false, "remove only what is left of projects that are gone")
	force = fl.Bool("force", false, "do not pull the work of a cloned project first")
	yes = fl.Bool("yes", false, "do not ask")
	fl.BoolVar(yes, "y", false, "") // -y: hidden, help shows it by --yes
	return fl, all, leftovers, force, yes, machines
}

// rmLeftovers removes leftovers of gone projects except p: sure ones without
// asking, ones that may only look gone (Leftover.Unsure) after asking. A p
// without settings is no project: an old log or lock of it is a leftover, as
// self status says.
func rmLeftovers(ctx context.Context, p *project.Project, home string, force, yes bool) error {
	if p != nil && !hasSettings(p) {
		p = nil
	}
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	defer cancel()
	e := leftoverEnv(mctx, home, p)
	e.Ctx = ctx
	if e.MachinesErr != nil {
		return fmt.Errorf("nothing removed, the machines cannot be listed: %w", e.MachinesErr)
	}
	var ls []check.Leftover
	for _, l := range check.FindLeftovers(e, false) {
		if len(l.Paths) > 0 {
			ls = append(ls, l)
		}
	}
	ls, repos := keepClones(ls, force)
	if len(repos) > 0 {
		fmt.Println(keptRepos(repos, "vmchamp rm --leftovers --force"))
	}
	if len(e.Kept) > 0 {
		ui.Warn(os.Stdout, "%s", ui.Clean(check.KeptText(e.Kept)))
	}
	if len(ls) == 0 {
		if len(e.Kept) == 0 {
			fmt.Println("no leftovers")
		} else {
			fmt.Println("nothing removed")
		}
		return nil
	}
	return removeLeftovers(ctx, ls, yes, canAsk(), stdin, os.Stdout, func() []check.Leftover {
		mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
		defer cancel()
		e := leftoverEnv(mctx, home, p)
		e.Ctx = ctx
		return check.FindLeftovers(e, false)
	})
}

// leftoverEnv is what check.FindLeftovers goes by: the machines of every
// engine, and which engines did not answer. An engine the settings of a
// project name is asked by itself: a listing of all leaves out one that does
// not answer without a word, and its machines would count as gone.
func leftoverEnv(ctx context.Context, home string, p *project.Project) *check.Env {
	e := &check.Env{Ctx: ctx, Home: home, Project: p}
	var cerr error
	var more []engine.Machine
	var silent []string
	var wg sync.WaitGroup
	wg.Go(func() { more, silent = savedEnginesMachines(ctx) })
	e.Machines, e.MachinesErr, cerr = installedMachines(ctx)
	wg.Wait()
	for _, m := range more {
		if !slices.ContainsFunc(e.Machines, func(o engine.Machine) bool { return o.Name == m.Name }) {
			e.Machines = append(e.Machines, m)
		}
	}
	e.Silent = silentFor(cerr, silent)
	return e
}

// silentFor is check.Env.Silent, for the host's engine's error cerr and the
// engines silent of the settings.
func silentFor(cerr error, silent []string) func(string) string {
	return func(path string) string {
		if path != "" && !dockerSettings(path) && loadsSettings(path) {
			return "" // a vm
		}
		if path != "" {
			if ep, ok := savedEngine(path); ok && slices.Contains(silent, ep.Host) {
				return engineHostText(ep.Host)
			}
		} else if len(silent) > 0 {
			return engineHostText(silent[0])
		}
		if cerr != nil {
			return "of this host (" + engine.DownReason(cerr) + ")"
		}
		return ""
	}
}

func engineHostText(host string) string { return strings.TrimPrefix(host, "unix://") }

func loadsSettings(path string) bool {
	s, err := settings.Load(path)
	return err == nil && s != nil
}

// savedEnginesMachines are the machines on the engines saved settings name,
// and those of them that did not answer (Endpoint.Host).
func savedEnginesMachines(ctx context.Context) (ms []engine.Machine, silent []string) {
	dir, err := project.SettingsDir()
	if err != nil {
		return nil, nil
	}
	i := slices.IndexFunc(engine.Registered(), func(b engine.Backend) bool { return b.Caps().HostEngine })
	if i < 0 {
		return nil, nil
	}
	b := engine.Registered()[i]
	confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
	var mu sync.Mutex
	var wg sync.WaitGroup
	asked := map[string]bool{}
	for _, c := range confs {
		ep, ok := savedEngine(c)
		if !ok || asked[ep.Host] {
			continue
		}
		asked[ep.Host] = true
		wg.Go(func() {
			got, err := b.Machines(engine.WithEndpoint(ctx, ep))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				silent = append(silent, ep.Host)
				return
			}
			for _, m := range got {
				if engine.OwnSetup(m.Labels) {
					ms = append(ms, m)
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(silent)
	return ms, silent
}

// removeLeftover removes l under its project's machine lock, unless that is
// held or its directory is back: why it was kept, "" if it is gone.
func removeLeftover(ctx context.Context, l check.Leftover) (kept string, err error) {
	if l.Key != "" {
		dir, err := project.ProjectsCacheDir()
		if err != nil {
			return "", err
		}
		lock := filepath.Join(dir, l.Key+".machine.lock")
		lctx, cancel := context.WithTimeout(ctx, leftoverLockWait)
		unlock, err := engine.LockFile(lctx, lock, nil)
		cancel()
		if ctx.Err() != nil {
			return "", ctx.Err()
		} else if errors.Is(err, context.DeadlineExceeded) {
			return "another vmchamp works on it", nil
		} else if err != nil {
			return "", err
		}
		defer engine.RemoveLock(lock) // after the unlock
		defer unlock()
		if l.Kind == "gone project" && l.Dir != "" {
			if _, err := os.Lstat(l.Dir); !errors.Is(err, fs.ErrNotExist) {
				return "its directory is there again", nil
			}
		}
	}
	// The locks first: a held one keeps all of it.
	for _, path := range l.Paths {
		if strings.HasSuffix(path, ".lock") && !strings.HasSuffix(path, ".machine.lock") {
			if held, err := engine.RemoveLock(path); err != nil {
				return "", err
			} else if held {
				return "another vmchamp works on it", nil
			}
		}
	}
	for _, path := range l.Paths {
		if strings.HasSuffix(path, ".lock") {
			continue
		}
		// Homes hold read-only dirs os.RemoveAll cannot empty, and files of
		// other users.
		if err := removeHome(ctx, path); err != nil {
			return "", err
		}
	}
	return "", nil
}

// leftoverLockWait is how long a leftover's machine lock may be held.
var leftoverLockWait = 2 * time.Second

// removeLeftovers removes sure leftovers without asking, and those with a
// home and unsure ones if yes or the user agrees. Without a terminal or yes,
// these are an error naming --yes (wouldAsk) and nothing is removed. again
// (nil: not) finds the leftovers anew after a question, which may wait long:
// what is none any more stays.
func removeLeftovers(ctx context.Context, ls []check.Leftover, yes, interactive bool, in *bufio.Reader, out io.Writer, again func() []check.Leftover) error {
	var sure, ask []check.Leftover
	for _, l := range ls {
		if l.Unsure != "" || l.Home {
			ask = append(ask, l)
		} else {
			sure = append(sure, l)
		}
	}
	if len(ask) > 0 && !yes && !interactive {
		var what []string
		for _, l := range ask {
			s := ui.Clean(l.Label)
			if l.Unsure != "" {
				s += " (" + ui.Clean(l.Unsure) + ")"
			}
			what = append(what, s)
		}
		return wouldAsk("Remove "+strings.Join(what, ", ")+" (not found, maybe only moved; homes too)?", "--yes")
	}
	for _, l := range sure {
		fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
	}
	if len(ask) > 0 && !yes {
		fmt.Fprintln(out, "not found, maybe only moved:")
		for _, l := range ask {
			fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
		}
		ok, err := ui.Confirm(ctx, in, out, fmt.Sprintf("Remove these %d (homes too)?", len(ask)), false)
		if err != nil {
			return err
		}
		if !ok {
			ask = nil
		} else if again != nil {
			now := again()
			ask = slices.DeleteFunc(ask, func(l check.Leftover) bool {
				still := slices.ContainsFunc(now, func(o check.Leftover) bool { return o.Kind == l.Kind && o.Key == l.Key && o.Label == l.Label })
				if !still {
					ui.Warn(out, "%s is kept: it is no leftover any more", ui.Clean(l.Label))
				}
				return !still
			})
		}
	}
	var gone []check.Leftover
	var keys []string
	for _, l := range append(sure, ask...) {
		has := sshKeysIn(l.Paths)
		if why, err := removeLeftover(ctx, l); err != nil {
			return err
		} else if why != "" {
			ui.Warn(out, "%s is kept: %s", ui.Clean(l.Label), why)
			continue
		}
		keys, gone = append(keys, has...), append(gone, l)
	}
	if len(gone) == 0 {
		fmt.Fprintln(out, "nothing removed")
		return nil
	}
	// The ssh keys only they had.
	forgotten, warns := sshForget(keys)
	line := fmt.Sprintf("removed %d %s", len(gone), plural(len(gone), "leftover"))
	if f := sshForgotten(forgotten); f != "" {
		line += ", " + f
	}
	fmt.Fprintln(out, line)
	printSSHWarnings(out, warns)
	return nil
}

// rm removes the projects of -m (default: the current one). It resolves
// all first, so a wrong name removes nothing.
func rm(ctx context.Context, args []string) error {
	fl, all, leftovers, force, yes, machines := rmFlags()
	if pos := parseInterspersed(fl, args); len(pos) > 0 {
		for _, a := range pos {
			if namesMachine(ctx, a) {
				line := "vmchamp rm"
				for _, m := range append(slices.Clone(*machines), pos...) {
					line += machineOpt(m)
				}
				commandError(fl.Name(), "%s: the machine goes with -m: %s", a, line)
			}
		}
		commandError(fl.Name(), "unexpected arguments %q", pos)
	}
	if *all && len(*machines) > 0 || *leftovers && len(*machines) > 1 {
		commandError(fl.Name(), "--all takes no -m, --leftovers one at most")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// --all removes the leftovers too.
	if *leftovers && !*all {
		p, err := target(ctx, strings.Join(*machines, ""))
		if err != nil {
			return err
		}
		return rmLeftovers(ctx, p, home, *force, *yes)
	}
	if *all {
		return rmAll(ctx, home, *force, *yes)
	}
	args = *machines
	if len(args) == 0 {
		args = []string{""}
	}
	var ps []*project.Project
	for _, arg := range args {
		p, err := targetOf(ctx, arg, targetOpts{reserved: true})
		if err != nil {
			return err
		}
		// A name and its directory may be the same machine.
		if !slices.ContainsFunc(ps, func(q *project.Project) bool { return q.VM() == p.VM() }) {
			ps = append(ps, p)
		}
	}
	// One failure does not stop the others.
	var errs []error
	for _, p := range ps {
		if err := rmOne(ctx, p, home, *force, *yes); err != nil {
			if len(ps) == 1 {
				return err
			}
			ui.Error(os.Stderr, fmt.Errorf("%s: %w", p.Name, err))
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%d of %d not removed", len(errs), len(ps))
	}
	return nil
}

// rmOne removes everything p produced: machine, ssh config, settings and the
// home kept on the host; it needs no engine. A cloned project's repo is pulled
// first (pullClone), and nothing is removed if that fails, unless force.
func rmOne(ctx context.Context, p *project.Project, home string, force, yes bool) error {
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	m, err := ownVM(ctx, p, task.Log())
	var taken *takenError
	if errors.As(err, &taken) {
		// Another project's machine has p's saved name, so p has none; remove
		// the rest of p.
		m, err = nil, nil
	}
	if err != nil {
		return err
	}
	ok, homeDir, err := confirmRm(ctx, task, p, m, yes)
	if err != nil {
		return err
	} else if !ok {
		task.Stop()
		fmt.Println("nothing removed")
		return nil
	}
	// p's machine lock (after the question, which may wait long), not the
	// engine's: a start building on the engine does not hold rm up.
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	var pulled string
	var notes []string
	if cloned(p) {
		if homeDir != "" && !force {
			// The machine goes anyway, whether booted for this or not.
			if pulled, notes, _, err = pullClone(ctx, task, p, m, home); err != nil {
				return fmt.Errorf("could not pull /work, so nothing was removed (%w): %s", err, ui.Cyan("vmchamp rm --force"+hereOpt(p)))
			}
		}
		removeRemote(ctx, p)
	}

	if m != nil || homeDir != "" || hasSettings(p) {
		// Only with something to remove, else the line would say nothing.
		task.Phase("removing")
	}
	var removed []string
	if m != nil {
		removed = append(removed, p.Name+sizeOf(machineUsage(ctx, m)))
	}
	homeSize := ""
	if homeDir != "" {
		homeSize = sizeOf(homeUsage(ctx, homeDir))
	}
	stopBridge(task, p)
	// Its sshfs mounts first: without the machine they would hang.
	closed, cerrs := closeSSHFS(p)
	defer printClosed(os.Stdout, closed, cerrs)
	if m != nil {
		if err := engine.Discard(ctx, engine.BackendOf(m), task.Log(), p.VM()); err != nil {
			return err
		}
	}
	if m != nil && engine.CapsOf(m.Backend).Artifact != engine.ArtifactDisk {
		removeCustomImages(ctx, task, p)
	}
	// The machine is gone; its lock file goes with the cache files.
	unlock()
	removeCacheFiles(task, p)
	if ownsSSHConfig(p, m, taken != nil) {
		if err := removeSSHConfig(home, p.Name); err != nil {
			return err
		}
	}
	var old *settings.Settings // for its devices' access rules and its ssh keys
	if path, err := p.SettingsFile(); err == nil {
		old, _ = settings.Load(path)
	}
	if gone, err := removeSettings(p); err != nil {
		return err
	} else if gone {
		removed = append(removed, "settings")
	}
	// The ssh keys only this machine had: no other one could use them,
	// and auth ssh load would load them on.
	forgotten, sshWarns := sshForget(sshKeysOf(old))
	if f := sshForgotten(forgotten); f != "" {
		removed = append(removed, f)
	}
	var pruned []string
	// A vm's custom layer goes here: its owner (CustomFile) is gone.
	if n, freed := engine.PruneVMBases(task.Log()); n > 0 {
		pruned = append(pruned, counted(n, "unused vm base disk")+sizeOf(freed, nil))
	}
	if n, freed := engine.PruneVMAssets(); n > 0 {
		pruned = append(pruned, counted(n, "unused vm tool bundle")+sizeOf(freed, nil))
	}
	kept, err := cleanHome(ctx, p, homeDir)
	if err != nil {
		return err
	}
	if homeDir != "" {
		removed = append(removed, "home"+homeSize)
	}
	removed = append(removed, pruned...)
	task.Stop()
	fmt.Println(result(p, removed, kept))
	if pulled != "" {
		fmt.Println(pulled)
	}
	for _, note := range notes {
		ui.Warn(os.Stdout, "%s", note)
	}
	printSSHWarnings(os.Stdout, sshWarns)
	unusedHint(old, pluggedUSB)
	return nil
}

// rmAllMachines lists the machines for rm --all; noContainers: the host
// engine does not answer. Tests replace it.
var rmAllMachines = func(ctx context.Context, task *ui.Task) (ms []engine.Machine, noContainers bool, err error) {
	// A container left out would count as no machine and lose its home, so
	// without the host's engine projects on the container backend are kept.
	cs, err := engine.DockerMachines(ctx)
	noContainers = errors.Is(err, engine.ErrDefaultEngineDown)
	if noContainers {
		task.Warn("the host's engine does not answer (%s): projects on the container backend are kept", engine.DownReason(err))
	} else if err != nil {
		return nil, false, err
	}
	vs, err := engine.VMMachines(ctx)
	if err != nil {
		return nil, false, err
	}
	return append(cs, vs...), noContainers, nil
}

// rmAll is rm --all: it removes every project and scratch machine, also those
// without a machine. Projects whose directory still exists, or that may only
// look gone, are asked for once; without a terminal or yes that is an error
// before anything goes. The login machine, the builder vm, base disks and
// images stay.
func rmAll(ctx context.Context, home string, force, yes bool) error {
	task := ui.NewTask("rm --all", time.Now())
	defer task.Stop()
	engine.SetLockOwner("rm --all")
	// Not while another vmchamp builds or starts: a project without a
	// machine may be getting one.
	unlock, err := engine.LockAll(ctx, task.Log())
	if err != nil {
		return err
	}
	defer unlock()
	ms, noContainers, err := rmAllMachines(ctx, task)
	if err != nil {
		return err
	}
	var kept []string
	for _, m := range ms {
		// Machines that are not a project's are kept; vmchamp's own
		// (the login machine) unnamed.
		if project.NameOf(m.Name) != m.Name && !isLoginMachine(&m) {
			kept = append(kept, project.NameOf(m.Name))
		}
	}
	var sure, ask []check.Leftover
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	more, silent := savedEnginesMachines(mctx)
	cancel()
	e := &check.Env{Ctx: ctx, Home: home, Machines: append(ms, more...)}
	var cerr error
	if noContainers {
		cerr = errors.New("no answer")
	}
	e.Silent = silentFor(cerr, silent)
	ls, repos := keepClones(check.FindLeftovers(e, true), force)
	for _, k := range e.Kept {
		kept = append(kept, k.Name+" (the engine "+k.Engine+" does not answer)")
	}
	for _, l := range ls {
		// A project that may only look gone (moved, a drive not mounted) is asked for too.
		if l.Kind == "idle project" || l.Unsure != "" || l.Home && l.Kind == "gone project" {
			ask = append(ask, l)
		} else {
			sure = append(sure, l)
		}
	}
	if len(ask) > 0 && !yes {
		if !canAsk() {
			var what []string
			for _, l := range ask {
				what = append(what, ui.Clean(l.Label))
			}
			return wouldAsk("Remove "+strings.Join(what, ", ")+" (homes too)?", "--yes")
		}
		resume := task.Ask()
		fmt.Println("rm --all removes:")
		for _, l := range ask {
			fmt.Printf("    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
		}
		if len(kept) > 0 {
			fmt.Println(ui.Dim("kept, they have a machine (or as noted): " + strings.Join(kept, ", ")))
		}
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, fmt.Sprintf("Remove these %d (homes too)?", len(ask)), false)
		if err != nil {
			return err
		}
		if !ok {
			ask = nil
		}
		resume()
	}

	task.Phase("removing")
	var removed []string
	count := map[string]int{}
	var kinds, keys []string
	for _, l := range append(sure, ask...) {
		has := sshKeysIn(l.Paths)
		if why, err := removeLeftover(ctx, l); err != nil {
			return err
		} else if why != "" {
			kept = append(kept, l.Label+" ("+why+")")
			continue
		}
		keys = append(keys, has...)
		if l.Kind == "idle project" || l.Kind == "scratch" {
			removed = append(removed, l.Label)
			continue
		}
		if count[l.Kind] == 0 {
			kinds = append(kinds, l.Kind)
		}
		count[l.Kind]++
	}
	for _, k := range kinds {
		removed = append(removed, fmt.Sprintf("%d %s", count[k], plural(count[k], k)))
	}
	// The ssh keys only they had.
	forgotten, sshWarns := sshForget(keys)
	if f := sshForgotten(forgotten); f != "" {
		removed = append(removed, f)
	}

	task.Stop()
	line := "nothing removed"
	if len(removed) > 0 {
		line = "removed " + strings.Join(removed, ", ")
	}
	if len(kept) > 0 {
		line += " " + ui.Dim("· kept "+strings.Join(kept, ", "))
	}
	fmt.Println(line)
	if len(repos) > 0 {
		fmt.Println(keptRepos(repos, "vmchamp rm --all --force"))
	}
	printSSHWarnings(os.Stdout, sshWarns)
	return nil
}

func dockerSettings(path string) bool {
	if !strings.HasSuffix(path, project.SettingsExt) {
		return false
	}
	s, err := settings.Load(path)
	return err == nil && s != nil && s.OnEngine()
}

// anyDockerSettings tells whether a settings file in dir is of the container
// backend, so a machine of it would be a container.
func anyDockerSettings(dir string) bool {
	confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
	return slices.ContainsFunc(confs, dockerSettings)
}

// keepClones keeps, unless force, homes holding a cloned machine's repo:
// without its machine rm cannot pull it (pullClone).
func keepClones(ls []check.Leftover, force bool) (rest []check.Leftover, kept []string) {
	for _, l := range ls {
		if !force && slices.ContainsFunc(l.Paths, hasClone) {
			kept = append(kept, l.Label)
		} else {
			rest = append(rest, l)
		}
	}
	return rest, kept
}

func keptRepos(labels []string, force string) string {
	return ui.Dim(fmt.Sprintf("kept %s: %s the repo of a cloned machine, which rm cannot pull without it ·",
		strings.Join(labels, ", "), map[bool]string{true: "its home holds", false: "their homes hold"}[len(labels) == 1])) +
		" " + ui.Cyan(force) + ui.Dim(" removes it")
}

// cleanHome deletes dir, or if dir is "" returns p's kept home.
func cleanHome(ctx context.Context, p *project.Project, dir string) (kept string, err error) {
	if dir == "" {
		return keptHome(p), nil
	}
	return "", removeHome(ctx, dir)
}

// removeTree and emptyDir are seams for tests.
var removeTree, emptyDir = project.RemoveHome, engine.EmptyDir

// removeHome removes a home on the host. A container machine's home may hold
// files the user cannot remove (root's with a rootful engine, rootless
// Podman's subordinate ids); then the engine empties it as root first. Its
// Nix store goes too (project.NixDiskExt, NixVolumeExt); the volume first:
// while its engine does not answer, the home stays to try again.
func removeHome(ctx context.Context, dir string) error {
	if err := engine.RemoveNixVolume(ctx, dir); err != nil {
		return err
	}
	if err := removeHomeDir(ctx, dir); err != nil {
		return err
	}
	if err := os.Remove(dir + project.NixDiskExt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func removeHomeDir(ctx context.Context, dir string) error {
	err := removeTree(dir)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if fi, serr := os.Lstat(dir); serr != nil || !fi.IsDir() {
		return err
	}
	if eerr := emptyDir(ctx, dir); eerr != nil {
		return fmt.Errorf("%w; it holds files of other users, made in a container machine, which the engine could not remove either (%v): %s",
			err, eerr, ui.Cyan("sudo rm -rf "+tildeWord(dir)))
	}
	return removeTree(dir)
}

// removeSettings removes p's settings (so the next start asks setup again),
// network rules, blocked record, asks, custom setup and its log. It reports
// whether settings existed.
func removeSettings(p *project.Project) (bool, error) {
	files := []func() (string, error){p.SettingsFile, p.RulesFile, p.BlockedFile, p.AskFile, askLockFile(p), p.GitSeenFile, p.MountsFile,
		p.CustomFile, p.CustomLogFile, p.CustomStateFile}
	removed := false
	for i, file := range files {
		path, err := file()
		if err == nil {
			err = os.Remove(path)
			removed = removed || err == nil && i == 0
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
	}
	return removed, nil
}

// ownsSSHConfig: p has the machine, or no other project has it or saved the
// name.
func ownsSSHConfig(p *project.Project, m *engine.Machine, taken bool) bool {
	return m != nil || !taken && savedBy(p, savedNames()) == ""
}

func removeSSHConfig(home, name string) error {
	for _, f := range []string{sshConfigPath(home, name), knownHostsPath(home, name)} {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// keptHome is p's home on the host if it exists; only rm deletes it.
func keptHome(p *project.Project) string {
	dir, err := p.HomeDir()
	if err != nil {
		return ""
	}
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return dir
}
