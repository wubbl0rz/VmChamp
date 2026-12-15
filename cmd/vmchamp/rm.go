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
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// confirmRm asks once before rm removes p if it is not the current
// directory's project, is a scratch machine, has a machine or a home kept on
// the host. It returns whether to go on and the home to delete ("" for none).
// yes (rm --yes) answers yes.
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

// rmQuestion is rm's one-line question: "Remove app (stopped, home too)?",
// a scratch machine as "scratch NAME" (unless NAME says so), another
// directory's project with its directory (~ for the home dir); what stays
// without a kept home.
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
		return engine.TreeSize(ctx, dir)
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
// asking, ones that may only look gone (Leftover.Unsure) after asking.
func rmLeftovers(ctx context.Context, p *project.Project, home string, force, yes bool) error {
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
		fmt.Println(keptRepos(repos, "vmchamp rm --leftovers --force"))
	}
	if len(ls) == 0 {
		fmt.Println("no leftovers")
		return nil
	}
	return removeLeftovers(ctx, ls, yes, canAsk(), stdin, os.Stdout)
}

// removeLeftovers removes sure leftovers without asking, and unsure ones if
// yes or the user agrees. Without a terminal or yes, unsure ones are an error
// naming --yes (wouldAsk) and nothing is removed.
func removeLeftovers(ctx context.Context, ls []check.Leftover, yes, interactive bool, in *bufio.Reader, out io.Writer) error {
	var sure, ask []check.Leftover
	for _, l := range ls {
		if l.Unsure != "" {
			ask = append(ask, l)
		} else {
			sure = append(sure, l)
		}
	}
	if len(ask) > 0 && !yes && !interactive {
		var what []string
		for _, l := range ask {
			what = append(what, ui.Clean(l.Label)+" ("+ui.Clean(l.Unsure)+")")
		}
		return wouldAsk("Remove "+strings.Join(what, ", ")+" (not found, but maybe not gone; homes too)?", "--yes")
	}
	for _, l := range sure {
		fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
	}
	if len(ask) > 0 && !yes {
		fmt.Fprintln(out, "not found, but maybe not gone:")
		for _, l := range ask {
			fmt.Fprintf(out, "    %s: %s\n", ui.Bold(ui.Clean(l.Label)), ui.Clean(l.Detail))
		}
		ok, err := ui.Confirm(ctx, in, out, fmt.Sprintf("Remove these %d (homes too)?", len(ask)), false)
		if err != nil {
			return err
		}
		if !ok {
			ask = nil
		}
	}
	gone := append(sure, ask...)
	var keys []string
	for _, l := range gone {
		keys = append(keys, sshKeysIn(l.Paths)...)
		for _, path := range l.Paths {
			// Homes hold read-only dirs os.RemoveAll cannot empty, and files of
			// other users.
			if err := removeHome(ctx, path); err != nil {
				return err
			}
		}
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
		p, err := target(ctx, arg)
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
		if err := engine.BackendOf(m).Down(ctx, task.Log(), p.VM()); err != nil {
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

// rmAll is rm --all: it removes every project and scratch machine without a
// machine (a stopped one counts as a machine). Projects whose directory still
// exists, or that may only look gone, are asked for once; without a terminal
// or yes that is an error before anything goes. Shared state (builder, base
// disks, base images) goes only if no machine is left.
func rmAll(ctx context.Context, home string, force, yes bool) error {
	task := ui.NewTask("rm --all", time.Now())
	defer task.Stop()
	engine.SetLockOwner("rm --all")
	// Not while another vmchamp builds: it may need the builder or bases,
	// which go here.
	unlock, err := engine.LockAll(ctx, task.Log())
	if err != nil {
		return err
	}
	defer unlock()
	// A container left out would count as no machine and lose its home, so
	// without the host's engine projects on the container backend are kept.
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
		// Machines that are not a project's are kept.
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
		keys = append(keys, sshKeysIn(l.Paths)...)
		for _, path := range l.Paths {
			// Homes hold read-only dirs os.RemoveAll cannot empty, and files of
			// other users.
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
	// The ssh keys only they had.
	forgotten, sshWarns := sshForget(keys)
	if f := sshForgotten(forgotten); f != "" {
		removed = append(removed, f)
	}

	if len(kept) == 0 {
		// Directly, not via connect, which would start or create the builder
		// just to delete it.
		if engine.HasQBuilder() {
			size := engine.QBuilderUsage()
			if err := engine.DeleteQBuilder(ctx); err != nil {
				return err
			}
			removed = append(removed, engine.QBuilderName+sizeOf(size, nil))
		}
		nl, lsize := engine.VMLayerDisks()
		n, size := engine.VMBaseDisks()
		if err := engine.RemoveVMBases(); err != nil {
			return err
		}
		if n > nl {
			removed = append(removed, counted(n-nl, "unused vm base disk")+sizeOf(size-lsize, nil))
		}
		if nl > 0 {
			removed = append(removed, counted(nl, "vm features layer")+sizeOf(lsize, nil))
		}
		if size, err = engine.RemoveVMDownloads(); err != nil {
			return err
		}
		if size > 0 {
			removed = append(removed, "vm downloads"+sizeOf(size, nil))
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
		fmt.Println(keptRepos(repos, "vmchamp rm --all --force"))
	}
	printSSHWarnings(os.Stdout, sshWarns)
	return nil
}

// keepContainers keeps leftovers with container-backend settings: without
// the host's engine rm --all cannot tell whether their container exists.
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
// Podman's subordinate ids); then the engine empties it as root first.
func removeHome(ctx context.Context, dir string) error {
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
