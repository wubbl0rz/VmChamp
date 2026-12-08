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
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// confirmRm asks once before rm removes p: when it is another
// project than the current directory's or a scratch machine, when it has
// a machine (running or stopped), or a home kept on the host. It returns
// whether to go on, and the home to delete ("" for none). Without a
// terminal it refuses, unless only the home is at stake: that stays.
// yes (rm --yes) is the answer yes, asked or not: all of it goes.
func confirmRm(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, yes bool) (bool, string, error) {
	var why []string
	if other := otherProject(p); other != "" {
		why = append(why, other)
	}
	switch {
	case m == nil:
	case m.Running():
		why = append(why, p.Name+" is running: open sessions in it end")
	default:
		why = append(why, p.Name+"'s machine is "+m.State)
	}
	home := keptHome(p)
	if home != "" {
		why = append(why, "its home on the host goes too, "+home)
	}
	if len(why) == 0 {
		return true, "", nil
	}
	if yes {
		return true, home, nil
	}
	if !ui.Interactive() {
		if len(why) == 1 && home != "" {
			return true, "", nil
		}
		return false, "", fmt.Errorf("%s: run rm in a terminal to confirm, or rm --yes", strings.Join(why, "; "))
	}
	defer t.Ask()()
	q := strings.Join(why, ". ") + ". Remove it?"
	if m != nil && home == "" {
		if p.Dir == "" {
			q += " Everything in it is lost"
		} else {
			q += " Everything outside /work is lost"
		}
	}
	ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, false)
	if !ok {
		home = ""
	}
	return ok, home, err
}

// result is the line rm leaves: what it removed, and where the home
// stays if it kept it (kept, "" if none).
func result(p *project.Project, removed []string, kept string) string {
	line := "removed " + strings.Join(removed, ", ")
	if len(removed) == 0 {
		line = "nothing removed" + ui.Aside(p.Name+" has no machine")
	}
	if kept != "" {
		line += " " + ui.Dim("· home kept in "+kept)
	}
	return line
}

// rmFlags returns the flag set of rm and its --all, --leftovers,
// --force and --yes (-y).
func rmFlags() (fl *flag.FlagSet, all, leftovers, force, yes *bool) {
	fl = newFlags("rm")
	all = fl.Bool("all", false, "remove every project and scratch machine without a machine\n(running or stopped), asking once for those whose directory\nis there; with no machine left also what they share")
	leftovers = fl.Bool("leftovers", false, "only delete what is left of projects that are gone (vmchamp\nself status shows them), not this project; asks only for a\nproject that may just look gone (its drive not mounted)")
	force = fl.Bool("force", false, "remove a cloned machine's repo without pulling it\nfirst, also when it cannot be pulled (no machine)")
	yes = fl.Bool("yes", false, "remove without asking (for scripts, without a terminal too);\nnot with --all or --leftovers")
	fl.BoolVar(yes, "y", false, "") // -y: hidden, help shows it by --yes
	return fl, all, leftovers, force, yes
}

// rmLeftovers deletes what check.FindLeftovers finds that is gone: for
// sure without asking, what may only look gone (Leftover.Unsure) after
// asking; p, the current project, stays.
func rmLeftovers(ctx context.Context, p *project.Project, home string, force bool) error {
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	defer cancel()
	ms, msErr, _ := installedMachines(mctx)
	var ls []check.Leftover
	for _, l := range check.FindLeftovers(&check.Env{Ctx: ctx, Home: home, Project: p, Machines: ms, MachinesErr: msErr}, false) {
		if len(l.Paths) > 0 {
			ls = append(ls, l)
		}
	}
	ls, repos := keepClones(ls, force)
	if len(repos) > 0 {
		fmt.Println(ui.Dim(keptRepos(repos)))
	}
	if len(ls) == 0 {
		fmt.Println("no leftovers")
		return nil
	}
	return removeLeftovers(ctx, ls, ui.Interactive(), stdin, os.Stdout)
}

// removeLeftovers removes ls for rmLeftovers: those gone for sure
// without asking, as rm --all; those that may only look gone
// (Leftover.Unsure) if interactive and the user says so on in and out,
// else they are kept.
func removeLeftovers(ctx context.Context, ls []check.Leftover, interactive bool, in *bufio.Reader, out io.Writer) error {
	var sure, ask []check.Leftover
	for _, l := range ls {
		if l.Unsure != "" {
			ask = append(ask, l)
		} else {
			sure = append(sure, l)
		}
	}
	for _, l := range sure {
		fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
	}
	if len(ask) > 0 {
		if !interactive {
			for _, l := range ask {
				fmt.Fprintf(out, "kept %s: %s (no terminal to ask)\n", ui.Clean(l.Label), ui.Clean(l.Unsure))
			}
			ask = nil
		} else {
			fmt.Fprintln(out, "not found, but maybe not gone:")
			for _, l := range ask {
				fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
			}
			ok, err := ui.Confirm(ctx, in, out, "remove them? Their homes on the host go too", false)
			if err != nil {
				return err
			}
			if !ok {
				ask = nil
			}
		}
	}
	gone := append(sure, ask...)
	for _, l := range gone {
		for _, path := range l.Paths {
			// removeHome: homes hold read-only dirs os.RemoveAll cannot empty,
			// and files of other users.
			if err := removeHome(ctx, path); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(out, "removed %d %s\n", len(gone), plural(len(gone), "leftover"))
	return nil
}

// rm removes everything each project it is given produced (the current
// directory's without one), as rmOne does. It finds them all first, so
// a wrong name removes nothing. --all goes through all projects instead
// (rmAll), --leftovers only through what is left of projects that are
// gone (rmLeftovers).
func rm(ctx context.Context, args []string) error {
	fl, all, leftovers, force, yes := rmFlags()
	parseFlags(fl, args)
	if *all && fl.NArg() > 0 || *leftovers && fl.NArg() > 1 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	if *yes && (*all || *leftovers) {
		// Those ask only where a project may just look gone: no --yes.
		commandError(fl.Name(), "--yes is not for --all or --leftovers")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// --all removes the leftovers too: with it, --leftovers adds nothing.
	if *leftovers && !*all {
		p, err := target(ctx, fl.Arg(0))
		if err != nil {
			return err
		}
		return rmLeftovers(ctx, p, home, *force)
	}
	if *all {
		return rmAll(ctx, home, *force)
	}
	args = fl.Args()
	if len(args) == 0 {
		args = []string{""}
	}
	var ps []*project.Project
	for _, arg := range args {
		p, err := target(ctx, arg)
		if err != nil {
			return err
		}
		// Twice the same machine (a name and its directory) is one.
		if !slices.ContainsFunc(ps, func(q *project.Project) bool { return q.VM() == p.VM() }) {
			ps = append(ps, p)
		}
	}
	// One that fails does not keep the others.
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

// rmOne removes everything project p produced: the VM, the ssh config
// entry, the settings and the home kept on the host, after asking when
// confirmRm says so (yes: rm --yes, without asking); it needs no engine.
// Of a cloned project it first pulls the machine's repo, which goes with
// the home (pullClone), and removes nothing if it cannot; unless force.
func rmOne(ctx context.Context, p *project.Project, home string, force, yes bool) error {
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	m, err := ownVM(ctx, p, task.Log())
	var taken *takenError
	if errors.As(err, &taken) {
		// Another project's machine has p's name (p saved it before that
		// one started): p has none, rm removes the rest of p.
		m, err = nil, nil
	}
	if err != nil {
		return err
	}
	// Ask first, then remove.
	ok, homeDir, err := confirmRm(ctx, task, p, m, yes)
	if err != nil {
		return err
	} else if !ok {
		task.Stop()
		fmt.Println("nothing removed")
		return nil
	}
	var pulled string
	var notes []string
	if cloned(p) {
		if homeDir != "" && !force {
			// Booted for it or not: the machine goes anyway.
			if pulled, notes, _, err = pullClone(ctx, task, p, m, home); err != nil {
				return fmt.Errorf("nothing removed: %w; rm --force removes it without pulling /work first", err)
			}
		}
		removeRemote(ctx, p)
	}

	if m != nil || homeDir != "" || hasSettings(p) {
		// Not without a thing to remove: the line would say nothing.
		task.Phase("removing")
	}
	var removed []string
	if m != nil {
		removed = append(removed, p.Name)
	}
	stopBridge(task, p)
	if m != nil {
		if err := engine.BackendOf(m).Down(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
	}
	removeCacheFiles(task, p)
	if ownsSSHConfig(p, m, taken != nil) {
		if err := removeSSHConfig(home, p.Name); err != nil {
			return err
		}
	}
	if gone, err := removeSettings(p); err != nil {
		return err
	} else if gone {
		removed = append(removed, "settings")
	}
	if n, freed := engine.PruneVMBases(task.Log()); n > 0 {
		removed = append(removed, fmt.Sprintf("%d vm base %s (%s)", n, plural(n, "disk"), ui.Bytes(freed)))
	}
	if n, freed := engine.PruneVMAssets(); n > 0 {
		removed = append(removed, fmt.Sprintf("%d unused vm tool %s (%s)", n, plural(n, "bundle"), ui.Bytes(freed)))
	}
	kept, err := cleanHome(ctx, p, homeDir)
	if err != nil {
		return err
	}
	if homeDir != "" {
		removed = append(removed, "home")
	}
	task.Stop()
	fmt.Println(result(p, removed, kept))
	if pulled != "" {
		fmt.Println(pulled)
	}
	for _, note := range notes {
		ui.Warn(os.Stdout, "%s", note)
	}
	return nil
}

// rmAll is rm --all: of every project and scratch machine that has
// no machine (a stopped one counts as one) it deletes all, as rm would:
// without asking if the directory is gone or for a scratch machine, after
// asking (once for all) if the directory is still there. Those with a
// machine stay. What projects share, the builder VM, the base disks and
// their record, and the base images, goes only if no machine is left.
func rmAll(ctx context.Context, home string, force bool) error {
	task := ui.NewTask("rm --all", time.Now())
	defer task.Stop()
	engine.SetLockOwner("rm --all")
	// Not while another vmchamp builds anywhere: it may need a builder,
	// the bases or the record of them, which all go.
	unlock, err := engine.LockAll(ctx, task.Log())
	if err != nil {
		return err
	}
	defer unlock()
	// A container left out would count as no machine: its home would go.
	// Without the host's default engine (not usable, say permission
	// denied) the projects on the container backend are kept instead.
	cs, err := engine.DockerMachines(ctx)
	noContainers := errors.Is(err, engine.ErrDefaultEngineDown)
	if noContainers {
		task.Warn("the host's engine does not answer (%s): projects on the container backend are kept", engine.DownReason(err))
	} else if err != nil {
		return err
	}
	vs, err := engine.VMMachines(ctx)
	if err != nil {
		return err
	}
	ms := append(cs, vs...)
	var kept []string
	for _, m := range ms {
		// What is not a project's machine is no one's.
		if project.NameOf(m.Name) != m.Name {
			kept = append(kept, project.NameOf(m.Name))
		}
	}
	var sure, ask []check.Leftover
	ls, repos := keepClones(check.FindLeftovers(&check.Env{Ctx: ctx, Home: home, Machines: ms}, true), force)
	if noContainers {
		var onDocker []string
		ls, onDocker = keepContainers(ls)
		kept = append(kept, onDocker...)
	}
	for _, l := range ls {
		// A project that may only look gone (a drive not mounted) is asked for too.
		if l.Kind == "idle project" || l.Unsure != "" {
			ask = append(ask, l)
		} else {
			sure = append(sure, l)
		}
	}
	if len(ask) > 0 {
		if !ui.Interactive() {
			for _, l := range ask {
				kept = append(kept, l.Label+" (no terminal to ask)")
			}
			ask = nil
		} else {
			resume := task.Ask()
			fmt.Println("rm --all removes:")
			for _, l := range ask {
				fmt.Printf("    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
			}
			if len(kept) > 0 {
				fmt.Println(ui.Dim("kept, they have a machine (or as noted): " + strings.Join(kept, ", ")))
			}
			ok, err := ui.Confirm(ctx, stdin, os.Stdout, "remove them? Their homes on the host go too", false)
			if err != nil {
				return err
			}
			if !ok {
				ask = nil
			}
			resume()
		}
	}

	task.Phase("removing")
	var removed []string
	count := map[string]int{}
	var kinds []string
	for _, l := range append(sure, ask...) {
		for _, path := range l.Paths {
			// removeHome: homes hold read-only dirs os.RemoveAll cannot empty,
			// and files of other users.
			if err := removeHome(ctx, path); err != nil {
				return err
			}
		}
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

	if len(kept) == 0 {
		// First, and then only the host's engine: connect would start
		// (or create) the builder just to delete it.
		if engine.HasQBuilder() {
			size := engine.QBuilderUsage()
			if err := engine.DeleteQBuilder(ctx); err != nil {
				return err
			}
			removed = append(removed, engine.QBuilderName+" ("+ui.Bytes(size)+")")
		}
		nl, lsize := engine.VMLayerDisks()
		n, size := engine.VMBaseDisks()
		if err := engine.RemoveVMBases(); err != nil {
			return err
		}
		if n > nl {
			removed = append(removed, plural(n-nl, "vm base disk")+" ("+ui.Bytes(size-lsize)+")")
		}
		if nl > 0 {
			removed = append(removed, plural(nl, "vm features layer")+" ("+ui.Bytes(lsize)+")")
		}
		if size, err = engine.RemoveVMDownloads(); err != nil {
			return err
		}
		if size > 0 {
			removed = append(removed, "vm downloads ("+ui.Bytes(size)+")")
		}
		cli, err := engine.NewClient(ctx)
		switch {
		case errors.Is(err, engine.ErrDefaultEngineDown):
			task.Warn("the host's engine does not answer (%s): its base images stay", engine.DownReason(err))
		case err != nil && !errors.Is(err, engine.ErrNoEngine):
			return err
		}
		if cli != nil {
			task.Phase("removing the base images")
			// The features' layers first: they are built on the bases.
			engine.RemoveTags(ctx, cli, plan.LayerRepo, "", nil, io.Discard)
			engine.RemoveTags(ctx, cli, plan.BaseRepo, "", nil, io.Discard)
			removed = append(removed, "base images")
		}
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
		fmt.Println(ui.Dim(keptRepos(repos)))
	}
	return nil
}

// keepContainers takes out of ls what has settings of the container
// backend: without the host's engine rm --all cannot see whether its
// container is there. It returns the rest and the labels of those kept.
func keepContainers(ls []check.Leftover) (rest []check.Leftover, kept []string) {
	for _, l := range ls {
		if slices.ContainsFunc(l.Paths, dockerSettings) {
			kept = append(kept, l.Label+" (container backend)")
		} else {
			rest = append(rest, l)
		}
	}
	return rest, kept
}

// dockerSettings tells whether path is a settings file of the container
// backend.
func dockerSettings(path string) bool {
	if !strings.HasSuffix(path, ".conf") {
		return false
	}
	s, err := settings.Load(path)
	return err == nil && s != nil && s.OnEngine()
}

// anyDockerSettings tells whether a settings file in dir (project.SettingsDir)
// is of the container backend: a machine of it would be a container.
func anyDockerSettings(dir string) bool {
	confs, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	return slices.ContainsFunc(confs, dockerSettings)
}

// keepClones takes out of ls, unless force, what holds the repo of an
// cloned machine in a home: without its machine rm cannot pull it
// (pullClone). It returns the rest and the labels of those kept.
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

// keptRepos says that keepClones kept the homes of labels.
func keptRepos(labels []string) string {
	return fmt.Sprintf("kept %s: %s the repo of a cloned machine, which rm cannot pull without it; rm --force removes it",
		strings.Join(labels, ", "), map[bool]string{true: "its home holds", false: "their homes hold"}[len(labels) == 1])
}

// cleanHome deletes dir (from confirmRm), or, if it is "", returns p's
// home if it is kept.
func cleanHome(ctx context.Context, p *project.Project, dir string) (kept string, err error) {
	if dir == "" {
		return keptHome(p), nil
	}
	return "", removeHome(ctx, dir)
}

// removeTree and emptyDir are project.RemoveHome and engine.EmptyDir;
// tests replace them.
var removeTree, emptyDir = project.RemoveHome, engine.EmptyDir

// removeHome removes dir, a home on the host (project.RemoveHome). A
// home of a container machine may hold files of other host users the
// user cannot remove: root's in the machine (rootful engine), rootless
// Podman's of its subordinate ids. Then the host's engine empties it as
// root (engine.EmptyDir), and the rest goes as before.
func removeHome(ctx context.Context, dir string) error {
	err := removeTree(dir)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if fi, serr := os.Lstat(dir); serr != nil || !fi.IsDir() {
		return err
	}
	if eerr := emptyDir(ctx, dir); eerr != nil {
		return fmt.Errorf("%w; it holds files of other users (root or rootless Podman in a container machine made them), "+
			"which the engine could not remove either (%v): sudo rm -rf %s removes them", err, eerr, shq.Quote(dir))
	}
	return removeTree(dir)
}

// removeSettings removes the settings of p (rm), so that the next start
// asks setup again, and whether there were any, and its network rules
// and the record of what they refused.
func removeSettings(p *project.Project) (bool, error) {
	files := []func() (string, error){p.SettingsFile, p.RulesFile, p.BlockedFile, p.GitSeenFile}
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

// ownsSSHConfig tells whether the ssh config of p's name is p's: p has
// the machine (m), or no other project has it (taken) or saved that name.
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

// keptHome is the project's home on the host, if it is there ("" if
// not): it holds the user's files, only rm deletes it.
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
