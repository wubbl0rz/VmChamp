package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/custom"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func machineHash(p *project.Project, s *settings.Settings, fs plan.FeatureSet) string {
	return plan.MachineHash(p, s.Linux(), s.Image(), vmBase(s), fs)
}

// startYes (--yes, -y) answers yes to every question start would ask.
var startYes bool

// startNo (--no) answers no to every question: the machine stays as it is
// and start only prints what would change it. The bridge's restart after a
// reboot inside the machine passes it (startAgain).
var startNo bool

func startAnswer() answer {
	switch {
	case startYes:
		return answerYes
	case startNo:
		return answerNo
	}
	return answerAsk
}

// startLogin is vmchamp's own start of its login machine (vmchamp internal
// login-start), for a login or a renewal, with or without a terminal: no
// question. The machine is replaced when it has updates or a newer base is
// ready (its home, where the logins are, stays); an old image stays as it
// is, with its hint.
var startLogin bool

// imageAnswer answers offerRebuild's question, newerAnswer offerNewerBase's.
func imageAnswer() answer {
	if startLogin {
		return answerNo
	}
	return startAnswer()
}

func newerAnswer() answer {
	if startLogin {
		return answerYes
	}
	return startAnswer()
}

func checkAnswer(cmd string) {
	if startYes && startNo {
		commandError(cmd, "--yes and --no: give one of them")
	}
}

// startPairs are start's (scratch's) KEY=VALUE: the settings of a machine
// that has none yet (ensureSettings); nil if none are given.
var startPairs []string

// startFromName is --from's value; startFrom the template it names.
var startFromName string

// detach (--detach, -d): no ssh session, start ends at the ready line.
var detach bool

func startFlags(name string) *flag.FlagSet {
	fl := newFlags(name)
	fl.BoolVar(&recreate, "recreate", false, "rebuild the machine on the newest base; keep the home")
	fl.BoolVar(&verbose, "verbose", false, "show the full build output")
	fl.BoolVar(&detach, "detach", false, "start it, no ssh session")
	fl.BoolVar(&detach, "d", false, "")
	fl.BoolVar(&startYes, "yes", false, "do not ask; a new machine takes the proposed settings")
	fl.BoolVar(&startYes, "y", false, "")
	fl.StringVar(&startFromName, "from", "", "a new machine takes the settings of the template `NAME`")
	fl.BoolVar(&startNo, "no", false, "answer no to each question: keep the machine as it is")
	fl.BoolVar(&startDesktop, "desktop", false, "open the machine desktop in a viewer too (feature desktop)")
	fl.BoolVar(&startNoViewer, "no-viewer", false, "with --desktop: no viewer, only forward the desktop until Ctrl+C")
	fl.BoolVar(&runTTY, "tty", false, "with -- COMMAND: give it a terminal")
	fl.BoolVar(&runTTY, "t", false, "")
	if name == "scratch" {
		m := fl.String("machine", "", "the scratch machine, else a new one")
		fl.StringVar(m, "m", "", "")
	} else {
		machineFlag(fl)
	}
	return fl
}

// sessionExec is start's ssh session; tests replace it.
var sessionExec = execSSH

// needSession refuses to run without --detach when there is no terminal:
// start never skips the session on its own. opt names the machine for the
// fix (hereOpt, machineOpt).
func needSession(cmd, opt string) error {
	checkDesktopFlags(cmd)
	checkRun(cmd)
	// --no-viewer holds the forward instead of a session; a command needs
	// no terminal.
	if detach || startNoViewer || runArgv != nil || canAsk() {
		return nil
	}
	return fmt.Errorf("no terminal for the ssh session: %s", ui.Cyan("vmchamp "+cmd+opt+" --detach"))
}

func start(ctx context.Context, args []string) error {
	return startArgs(ctx, args, false)
}

// startArgs is start; replace means setup already agreed to replacing an
// outdated machine, so start does not ask again.
func startArgs(ctx context.Context, args []string, replace bool) error {
	args = splitRun(args)
	checkFromValue("start", args)
	p, home, pairs, err := loadPairs(ctx, startFlags("start"), args)
	if err != nil {
		return err
	}
	if startFrom, err = loadFrom("start", startFromName); err != nil {
		return err
	}
	startPairs = pairs
	checkAnswer("start")
	if err := needSession("start", hereOpt(p)); err != nil {
		return err
	}
	defer runOutput()()
	return startProject(ctx, p, home, replace)
}

// scratch starts the scratch machine -m names, or a new one with a random
// name.
func scratch(ctx context.Context, args []string) error {
	fl := startFlags("scratch")
	args = splitRun(args)
	checkFromValue("scratch", args)
	pos, pairs := splitPairs(parseInterspersed(fl, args))
	if len(pos) > 0 {
		if project.ValidName(pos[0]) {
			commandError(fl.Name(), "%s: the machine goes with -m: vmchamp scratch -m %s", pos[0], pos[0])
		}
		commandError(fl.Name(), "unexpected arguments %q", pos)
	}
	name := cmp.Or(fl.Lookup("machine").Value.String(), project.RandomName())
	if !project.ValidName(name) {
		commandError(fl.Name(), "%q is no machine name: lowercase letters, digits, - and _, at most 32", name)
	}
	if project.Reserved(name) {
		return reservedScratch(name)
	}
	checkPairs(fl.Name(), pairs)
	var err error
	if startFrom, err = loadFrom("scratch", startFromName); err != nil {
		return err
	}
	startPairs = pairs
	checkAnswer("scratch")
	if err := needSession("scratch", machineOpt(name)); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	defer runOutput()()
	return startProject(ctx, project.Scratch(name), home, false)
}

// lockMachine takes p's machine lock, waiting while another start, stop or
// the bridge holds it. The lock does not pass to ssh when start execs it.
func lockMachine(ctx context.Context, t *ui.Task, p *project.Project) (unlock func(), err error) {
	path, err := p.MachineLockFile()
	if err != nil {
		return nil, err
	}
	return engine.LockFile(ctx, path, func(ahead int) {
		ui.Sub(t.Log(), "another vmchamp%s starts or stops %s, waiting for it%s", engine.HolderText(path), p.Name, engine.AheadText(ahead))
	})
}

// startProject builds and starts p's machine as needed and connects to it
// (unless --detach). replace: an outdated machine is replaced without asking.
func startProject(ctx context.Context, p *project.Project, home string, replace bool) error {
	if err := startMachine(ctx, p, home, replace); err != nil {
		return err
	}
	// --desktop --no-viewer: the forward, held once the machine's lock
	// and the engine are let go.
	if desktopHold != nil {
		return desktopHold()
	}
	return nil
}

// startMachine is startProject until the machine is ready and, without
// --detach, ssh replaces vmchamp.
func startMachine(ctx context.Context, p *project.Project, home string, replace bool) error {
	s, err := startSettings(ctx, p)
	if err != nil {
		return err
	}
	opt := hereOpt(p)
	if p.Dir == "" {
		opt = machineOpt(p.Name)
	}
	if err := checkDesktop(p, s, opt); err != nil {
		return err
	}
	gpuWarn, err := engine.CheckGPU(s.GPU)
	if err != nil {
		return err
	}
	if gpuWarn != "" {
		ui.Warn(os.Stderr, "%s", gpuWarn)
	}
	started := time.Now()
	st := &starter{ctx: ctx, p: p, home: home, replace: replace, s: s, closeEngine: func() {}}
	warn, err := st.prepare()
	if err != nil {
		return err
	}
	// First: ssh-add may ask for passphrases, ahead of the progress line.
	if err := startSSHKeys(ctx, os.Stderr, s); err != nil {
		return err
	}

	st.task = ui.NewTask(p.Name, started)
	defer st.task.Stop()
	if warn != nil {
		st.task.Warn("your features: %v", warn)
	}
	// A mount a symlink leads to a sensitive dir (since its add, maybe).
	for _, m := range st.mounts {
		if m.Linked {
			st.task.Warn("mount %s", sensitiveWarning(m))
		}
	}
	// The engine is only needed to build; connect lazily (engineCli) and
	// release it (stopping a builder VM) before ssh replaces vmchamp.
	defer func() { st.closeEngine() }()

	if err := st.checkHost(); err != nil {
		return err
	}
	// Not with the bridge stopping it, nor another start or stop.
	unlock, err := lockMachine(ctx, st.task, p)
	if err != nil {
		return err
	}
	defer unlock()
	if err := st.findMachine(); err != nil {
		return err
	}
	if err := st.resume(); err != nil {
		return err
	}
	if err := st.replaceOutdated(); err != nil {
		return err
	}
	if err := st.wake(); err != nil {
		return err
	}
	if st.m == nil {
		if err := st.create(); err != nil {
			return err
		}
	}
	if err := st.setUp(); err != nil {
		return err
	}
	return st.connect()
}

// starter is the state shared by the steps of startProject.
type starter struct {
	ctx     context.Context
	p       *project.Project
	home    string
	replace bool // startProject's
	s       *settings.Settings
	task    *ui.Task

	key, pub     string // the user's ssh key (runcfg.EnsureKey)
	fs           plan.FeatureSet
	cat          map[string]*guest.Feature
	userFeatures map[string][]byte
	ref, hash    string // baseRef, machineHash
	backend      engine.Backend
	mounts       []mounts.Mount // the machine's extra host dirs (resolveMounts)
	custom       custom.Script  // the project's custom setup (projectCustom)

	// closeEngine releases the engine connection and the base lock.
	ec          *engineConn
	baseUnlock  func()
	closeEngine func()

	rp          recreatePlan // --recreate's
	fresh       string       // the ID of the image this start built, if it did
	newerAgreed bool         // a newer base is agreed to (offerNewerBase)
	src         *baseSource  // where a new machine comes from, once known
	// booted: this start booted or made the machine, so a running bridge
	// serves one that is gone (startBridge).
	booted bool
	// made: this start made the machine (create).
	made bool
	m    *engine.Machine // p's machine, nil while there is none
}

// startSettings runs before the progress line starts, so its questions are
// not timed.
func startSettings(ctx context.Context, p *project.Project) (*settings.Settings, error) {
	// Before anything is read or boots: no machine may reach the host
	// through p's directory or vmchamp's files.
	if err := checkPlace(ctx, p); err != nil {
		return nil, err
	}
	s, err := ensureSettings(ctx, p)
	if err != nil {
		return nil, err
	}
	if path, err := p.SettingsFile(); err != nil {
		return nil, err
	} else if err := recordEngine(ctx, p, s, path, settingsWhere(p)); err != nil {
		return nil, err
	}
	if err := checkMountable(p, s.Clone); err != nil {
		return nil, err
	}
	return s, nil
}

// prepare gathers what start needs and checks the settings before anything
// builds. warn is a non-fatal problem with the user's features.
func (st *starter) prepare() (warn, err error) {
	p, s := st.p, st.s
	engine.SetLockOwner("start " + p.Name)
	if st.key, st.pub, err = runcfg.EnsureKey(st.home); err != nil {
		return nil, err
	}
	if st.fs, st.cat, st.userFeatures, warn, err = projectFeatures(s); err != nil {
		return nil, err
	}
	if err := s.DistroMisfit(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, setupCommand(p))
	}
	if err := s.NoSudoConflict(func(n string) []string { return st.cat[n].Groups }); err != nil {
		return nil, fmt.Errorf("%w: %s", err, setupCommand(p))
	}
	if err := s.FeatureMisfit(guest.CatalogLookup(st.cat)); err != nil {
		return nil, fmt.Errorf("%w: %s", err, setupCommand(p))
	}
	// Before anything builds: a custom setup that does not parse stops it.
	if _, st.custom, err = projectCustom(p); err != nil {
		return nil, err
	}
	// Before anything builds: a mount missing or refused is an error.
	if st.mounts, err = resolveMounts(p, s); err != nil {
		return nil, err
	}
	st.ref = baseRef(p, s)
	st.hash = machineHash(p, s, st.fs)
	if st.backend, err = engine.BackendNamed(s.Backend); err != nil {
		return nil, err
	}
	// Before a build: closed may need what the host lacks (a vm's vsock).
	if err := engine.NetworkOK(s.Backend, s.Network); err != nil {
		return nil, err
	}
	if pf, ok := st.backend.(engine.Preflighter); ok {
		// E.g. virtiofsd's sandbox vs AppArmor's userns restriction.
		if err := pf.Preflight(st.ctx); err != nil {
			return nil, err
		}
	}
	return warn, nil
}

// lockBase takes p's base lock once, so two runs never build or replace the
// same base at once; other bases still build in parallel.
func (st *starter) lockBase() error {
	if st.baseUnlock != nil {
		return nil
	}
	u, err := engine.LockBase(st.ctx, st.task.Log(), baseOwner(st.p, st.s), st.s.Linux().Name)
	if err != nil {
		return err
	}
	st.baseUnlock = u
	prev := st.closeEngine
	st.closeEngine = func() { prev(); u() }
	return nil
}

// engineCli connects to the engine on first use, after taking the base lock.
func (st *starter) engineCli() (*engineConn, error) {
	if st.ec == nil {
		if err := st.lockBase(); err != nil {
			return nil, err
		}
		c, done, err := connectFor(st.ctx, st.task, st.s.Backend, st.s.Arch)
		if err != nil {
			return nil, err
		}
		st.ec = c
		prev := st.closeEngine // the base's unlock, after the engine
		st.closeEngine = func() { done(); prev() }
	}
	return st.ec, nil
}

func (st *starter) checkHost() error {
	p, s := st.p, st.s
	if s.Network == engine.NetFiltered {
		// netd reads the rules file: refuse one the machine can write.
		if _, err := p.SafeRulesFile(); err != nil {
			return err
		}
	}
	if c := engine.CapsOf(s.Backend); s.Devices != "" && c.Kind == engine.KindVM && !c.USB {
		return fmt.Errorf("devices: a vm gets no USB devices on this system; take them out: %s", setupCommand(p))
	}
	if s.OnEngine() {
		// Before any build: e.g. no container starts without the tun device.
		if err := engine.CheckEngine(st.ctx, machineDirs(p, s)...); err != nil {
			return err
		}
		caps := engine.EngineCapsOf(st.ctx)
		if err := s.NestedContainersMisfit(guest.CatalogLookup(st.cat), caps); err != nil {
			return fmt.Errorf("%w: %s", err, setupCommand(st.p))
		}
	}
	return nil
}

// findMachine finds p's machine, checks it may start, and offers to rebuild
// an old base or move to a newer one.
func (st *starter) findMachine() error {
	ctx, task, p, s := st.ctx, st.task, st.p, st.s
	task.Phase("looking for the machine")
	m, err := findVM(ctx, p, s.Backend, task.Log())
	if err != nil {
		return err
	}
	if m, err = own(p, m); err != nil {
		return err
	}
	if err := checkProjectReal(p, m); err != nil {
		return err
	}
	// Neither started nor rebuilt with older contents (downgrade guard).
	if err := madeByNewer(p.Name, m); err != nil {
		return err
	}
	st.m = m
	if recreate {
		if st.rp, err = planRecreate(p, m, st.fs.Names()); err != nil {
			return err
		}
	}
	if st.fresh, err = offerRebuild(ctx, task, st.engineCli, p, s, st.ref, m, imageAnswer()); err != nil {
		return err
	}
	// A newer base from self rebuild: yes replaces m without asking again.
	if st.fresh == "" && m != nil && !recreate {
		if st.fresh, st.newerAgreed, err = offerNewerBase(ctx, task, p, m, newerAnswer()); err != nil {
			return err
		}
	}
	return nil
}

// newSource finds the base and the features' layer for a new machine.
func (st *starter) newSource() (*baseSource, error) {
	b, err := findBase(st.ctx, st.task, st.lockBase, st.engineCli, st.p, st.s, st.ref)
	if err != nil {
		return nil, err
	}
	if b, err = layerSource(st.ctx, st.task, st.engineCli, st.p, st.s, b, st.fs, st.cat, recreate); err != nil {
		return nil, err
	}
	return customLayerSource(st.ctx, st.task, st.engineCli, st.p, st.s, b, st.ref, st.custom, recreate)
}

// replaceOld removes p's machine, but only after the new one's source is
// found, so a failure keeps the old machine.
func (st *starter) replaceOld() error {
	if st.src == nil {
		var err error
		if st.src, err = st.newSource(); err != nil {
			return err
		}
	}
	st.task.Phase("removing the old machine")
	stopBridge(st.task, st.p)
	if err := engine.BackendOf(st.m).Down(st.ctx, st.task.Log(), st.p.VM()); err != nil {
		return err
	}
	st.m = nil
	return nil
}

// replaceOutdated brings an existing machine in line with its settings:
// changed in place where possible, else replaced (after asking).
func (st *starter) replaceOutdated() error {
	if ok, err := st.outdated(); err != nil || !ok {
		return err
	}
	return st.replaceOld()
}

// outdated is replaceOutdated's decision: whether the machine is replaced.
func (st *starter) outdated() (bool, error) {
	ctx, task, p, m := st.ctx, st.task, st.p, st.m
	if m == nil {
		return false, nil
	}
	if st.rp.replace {
		return true, nil // --recreate: asked for, no question
	}
	why, rs := replaceReasons(m, st.s, p.User, st.hash, st.fresh)
	why = append(why, customChanged(m, custom.Hash(st.custom.LayerBody))...)
	rs, err := networkNow(ctx, task, p, m, rs)
	if err != nil {
		return false, err
	}
	return settle(p, m, why, rs, st.replace || st.newerAgreed, settleActions{
		warn:    func(msg string) { task.Warn("%s", msg) },
		resize:  func(r resize) error { return r.apply(ctx, task, m) },
		confirm: st.confirm,
		keep:    startAnswer() == answerNo,
	})
}

// confirm asks before the machine is replaced (confirmReplace). The login
// machine as vmchamp starts it (startLogin) is not asked about: its phase
// says why it is replaced.
func (st *starter) confirm(why []string) (bool, error) {
	if startLogin {
		st.task.Phase("replacing the machine (%s)", strings.Join(why, ", "))
		return true, nil
	}
	return confirmReplace(st.ctx, st.task, st.p, st.m, why, startAnswer())
}

// resume continues a halted machine (engine.Machine.Halted: alive, its
// guest does not run) before anything takes it for a stopped one, and
// says so when QEMU had paused it for a disk it could not write. One
// that cannot continue is an error saying what to run.
func (st *starter) resume() error {
	ctx, task, p, m := st.ctx, st.task, st.p, st.m
	if m == nil || !m.Halted() {
		return nil
	}
	if !m.Resumable() {
		return haltedError(p, m)
	}
	task.Phase("continuing the machine")
	mb := engine.BackendOf(m)
	err := mb.Boot(ctx, task.Log(), m)
	if he, ok := errors.AsType[*engine.HaltedError](err); ok {
		return stillHaltedError(p, m, he.State)
	}
	if err != nil {
		return err
	}
	now, err := mb.VM(ctx, task.Log(), p.VM())
	if err != nil {
		return err
	}
	if now == nil {
		return fmt.Errorf("%s vanished right after start", p.VM())
	}
	if now.Halted() {
		return stillHaltedError(p, m, now.State)
	}
	if m.State == "io-error" {
		task.Warn("%s was paused by QEMU, a disk could not be written (was the disk of the host full?) · continued now", p.Name)
	}
	st.m = now
	return nil
}

// wake boots a stopped machine, restarts a dead netd, and replaces a
// machine without ssh (after asking).
func (st *starter) wake() error {
	ctx, task, p := st.ctx, st.task, st.p
	var err error
	if st.m != nil && !st.m.Running() {
		task.Phase("starting the machine")
		// Rules allowed until the last stop, if that stop did not take
		// them out (the host crashed).
		sayEndAsks(task.Log(), p)
		// A fresh ssh port each boot: the old one may be taken by now.
		mb := engine.BackendOf(st.m)
		st.booted = true
		kernel := engine.KernelOf(st.m)
		if kernel.Next != "" {
			task.Phase("starting the machine with its new kernel %s", kernel.Next)
		}
		if err := mb.Boot(ctx, task.Log(), st.m); err != nil {
			return err
		}
		if st.m, err = mb.VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if st.m == nil {
			return fmt.Errorf("%s vanished right after start", p.VM())
		}
		kernelStarted(task, p, st.m, kernel)
	} else if st.m != nil {
		kernelWaits(task, p, st.m)
	}
	if st.m != nil && st.m.NetdLost {
		// A vm on macOS, or started by an older vmchamp.
		return fmt.Errorf("%s runs without its network helper and takes no new one while it runs: %s, then start again",
			p.Name, ui.Cyan("vmchamp stop"+projectOpt(p)))
	}
	if st.m != nil && st.m.NetdDown {
		// netd died (killed, host session ended): no network or ssh port
		// until it runs again.
		task.Phase("starting its network again")
		if err := netdRestart(ctx, st.m); err != nil {
			return err
		}
		if st.m, err = engine.BackendOf(st.m).VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if st.m == nil {
			return fmt.Errorf("%s vanished while its network started", p.VM())
		}
	}
	if m := st.m; m != nil {
		ok, err := replaceNoSSH(p, m, st.confirm)
		if err != nil {
			return err
		}
		if ok {
			return st.replaceOld()
		}
	}
	return nil
}

func (st *starter) create() error {
	ctx, task, p, s := st.ctx, st.task, st.p, st.s
	if st.src == nil {
		var err error
		if st.src, err = st.newSource(); err != nil {
			return err
		}
	}
	task.Phase("creating the machine")
	st.booted, st.made = true, true
	newEngineNoteOf(ctx, task.Print, p, s)
	o, err := st.upOptions()
	if err != nil {
		return err
	}
	switch engine.CapsOf(s.Backend).Artifact {
	case engine.ArtifactImage:
		// Containers get no CPU limit and the backend's default memory
		// limit (all but the host's reserve).
		o.Image = cmp.Or(st.src.image, st.ref)
		o.CPUs, o.MemMiB = 0, 0
		o.UserNS, o.NoNewPrivs = containerPrivs(s, st.cat)
		err = st.backend.Up(ctx, task.Log(), o)
	default:
		o.Disk, o.User = st.src.disk, p.User
		err = st.backend.Up(ctx, task.Log(), o)
	}
	if err != nil {
		return err
	}
	if st.m, err = st.backend.VM(ctx, task.Log(), p.VM()); err != nil {
		return err
	}
	if st.m == nil {
		return fmt.Errorf("%s vanished right after start", p.VM())
	}
	return nil
}

// upOptions returns the new machine's labels, mounts and sizes; create adds
// the image or disk. It creates the home on the host if missing.
func (st *starter) upOptions() (engine.UpOptions, error) {
	p, s := st.p, st.s
	labels := st.src.labels(st.hash, st.ref)
	labels[engine.SettingLabel("clone")] = strconv.FormatBool(s.Clone)
	labels[engine.SettingLabel("features")] = s.Features
	labels[engine.SettingLabel("mounts")] = mounts.Key(st.mounts)
	labels[engine.SettingLabel("sudo")] = strconv.FormatBool(!s.NoSudo)
	if s.Devices != "" {
		labels[engine.SettingLabel("usb")] = "true" // settings.VM's
	}
	if s.GPU != "" {
		labels[engine.SettingLabel("gpu")] = s.GPU // settings.VM's
		if s.GPUMemMiB > 0 {
			labels[engine.SettingLabel("gpu_memory")] = strconv.Itoa(s.GPUMemMiB)
		}
	}
	labels[userLabel] = p.User
	if h := custom.Hash(st.custom.LayerBody); h != "" {
		labels[plan.CustomLabel] = h
	}
	// The home lives on the host: it survives a new machine, rm deletes it.
	homeDir, err := p.HomeDir()
	if err != nil {
		return engine.UpOptions{}, err
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return engine.UpOptions{}, err
	}
	// Resolve symlinks once now; each boot then opens the real path without
	// following any (engine.checkVolumes, VMShare.Pin).
	if homeDir, err = realDir(homeDir); err != nil {
		return engine.UpOptions{}, err
	}
	var volumes []string
	switch {
	case p.Dir == "":
		labels[engine.ScratchLabel] = "true"
	case s.Clone:
		// /work is the machine's own repo, kept in its home (cloneRepo).
		labels[engine.ProjectLabel] = p.Dir
		work := filepath.Join(homeDir, cloneWork)
		if err := os.MkdirAll(work, 0o755); err != nil {
			return engine.UpOptions{}, err
		}
		volumes = append(volumes, work+":/work")
	default:
		labels[engine.ProjectLabel] = p.Dir
		real, err := realDir(p.Dir)
		if err != nil {
			return engine.UpOptions{}, err
		}
		labels[engine.ProjectRealLabel] = real
		volumes = append(volumes, real+":/work")
	}
	volumes = append(volumes, homeDir+":"+p.VMHome())
	if v, err := nixVolume(homeDir, s.Features); err != nil {
		return engine.UpOptions{}, err
	} else if v != "" {
		volumes = append(volumes, v)
	}
	o := engine.UpOptions{
		Name: p.VM(), Hostname: plan.Hostname(p), Labels: labels, Volumes: volumes, Mounts: mounts.Volumes(st.mounts),
		CPUs: s.CPUs, MemMiB: s.MemMiB, DiskGiB: s.DiskGiB, Nested: s.Nested, Balloon: s.Balloon, Network: s.Network,
		USB: s.Devices != "", GPU: s.GPU, GPUMemMiB: s.GPUMemMiB, Arch: s.Arch,
	}
	if s.Arch != "" {
		labels[engine.ArchLabel] = s.Arch
	}
	if o.USB && engine.CapsOf(s.Backend).Kind == engine.KindContainer {
		// For a rootless engine, which takes them only now.
		o.USBNodes = usableNodes(s.DeviceSpecs())
	}
	if o.DenyLog, err = p.BridgeLogFile(); err != nil {
		return engine.UpOptions{}, err
	}
	// Set in any mode, for a later in-place switch to filtered.
	if o.RulesFile, err = p.RulesFile(); err != nil {
		return engine.UpOptions{}, err
	}
	return o, nil
}

func (st *starter) setUp() error {
	if recreate && vmBase(st.s) {
		// The superseded layer, now that no machine uses it.
		engine.PruneVMBases(st.task.Log())
	}
	if st.m.VsockDown {
		st.task.Phase("starting its vsock device again")
		if err := engine.RestartVsockd(st.ctx, st.task.Log(), st.p.VM()); err != nil {
			return err
		}
	}
	st.task.Phase("setting up the machine")
	_, rootPub, err := rootKey()
	if err != nil {
		return err
	}
	if err := setupMachine(st.ctx, st.task, st.p, st.s, st.m, st.pub, rootPub, st.userFeatures); err != nil {
		return err
	}
	// Before ssh: Docker may restart for it.
	applyNetPools(st.ctx, st.task, st.p, st.s.FeatureNames(), st.m, netd.HostNetworks(), st.booted)
	return nil
}

// connect waits for ssh, writes the ssh config, starts the network, clones
// /work, and execs ssh (unless --detach).
func (st *starter) connect() error {
	ctx, task, p, m := st.ctx, st.task, st.p, st.m
	st.closeEngine()
	st.closeEngine = func() {}
	if !m.HasSSH() {
		// An old machine without ssh was replaced in wake, so this one is new.
		return fmt.Errorf("%s has no ssh port, made just now: its backend mapped none", p.VM())
	}
	task.Phase("waiting for ssh")
	if err := engine.WaitSSH(ctx, m, 60*time.Second); err != nil {
		return err
	}
	conf, err := writeSSHConfig(p, st.home, m, st.key, agentFor(p, st.s))
	if err != nil {
		return err
	}
	ensureInclude(task, p, st.home)
	// What git on this host would run from .git, new since the last check
	// (written while the machine was stopped, or by the host): checked
	// before the bridge starts its watch, whose first scan would record it
	// as told; said after the progress line, before the session.
	var gitNews bytes.Buffer
	gitCheck(ctx, &gitNews, p, startGitCould(p, m, st.made))
	had := hadLogins(p, st.made)
	// Before the clone: it may want the network.
	if err := startNetwork(ctx, task, p, m, engine.BackendOf(m), func() error { return ensureBridge(task, p, st.booted) }); err != nil {
		return err
	}
	if p.Dir != "" && m.Labels[engine.SettingLabel("clone")] == "true" {
		// As the machine was made, not as the settings say now.
		if err := cloneRepo(ctx, task, p, conf); err != nil {
			return fmt.Errorf("could not push the project into /work of the machine: %w", err)
		}
	}
	// With the network and /work: as the user would have them.
	runCustomUser(ctx, task, p, st.s, m, st.custom)
	// Before the session: Claude Code must start with a valid login.
	startClaudeAuth(ctx, task, p, st.s, m, had)
	startCodexAuth(ctx, task, p, st.s, m, had)

	task.Stop()
	// While the machine runs, the bridge watches .git (gitwatch).
	os.Stderr.Write(gitNews.Bytes())
	if recreate {
		fmt.Println(st.rp.result(p.Name))
	}
	if p.IsLogin() {
		// No ssh entry the user could use: vmchamp alone reaches it.
		fmt.Printf("%s  ready in %s\n", ui.Bold(p.Name), ui.Dur(task.Elapsed()))
	} else {
		fmt.Printf("%s  ready in %s %s %s\n", ui.Bold(p.Name), ui.Dur(task.Elapsed()), ui.Dim("·"), ui.Cyan("ssh "+thisSetup().Alias(p.Name)))
	}
	if startDesktop {
		// With --no-viewer it sets desktopHold, and there is no session.
		open := desktopOpen
		if st.s.GPU != "" {
			open = gpuDesktopOpen
		}
		if err := open(ctx, conf, p); err != nil || startNoViewer {
			return err
		}
	}
	// -d with a command: no shell, but the command runs as without -d.
	if detach && runArgv == nil {
		return nil
	}
	return sessionExec(conf, thisSetup().Alias(p.Name), p.Dir == "", runArgv)
}

// setupMachine runs plan.Setup in the running machine m; start does this
// every time.
func setupMachine(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine, pub, rootPub string, userFeatures map[string][]byte) error {
	mc := setupOf(p, s, m, pub, userFeatures)
	mc.RootPubKey = rootPub
	if now := untilStopNow(ctx, m); now != "" {
		// Until the machine stops: its next start has the setting's.
		mc = withUntilStop(mc, m, now, s.Network)
	}
	stderr := engine.HeadBuffer{Max: 64 << 10}
	err := engine.BackendOf(m).Exec(ctx, t.Log(), m.Name, engine.ExecOptions{Command: []string{"sh", "-c", plan.Setup(mc)}, Stderr: &stderr})
	rest := guestWarnings(t, stderr.String())
	if err != nil {
		if xe, ok := errors.AsType[*engine.ExecError](err); ok && xe.Output == "" {
			// Streamed to stderr, so the error has it not yet.
			xe.Output = rest
		}
		return fmt.Errorf("setting up the machine: %w", err)
	}
	return nil
}

// guestWarnings shows the plan.WarnMarker lines of a script's stderr out as
// warnings that stay (on a terminal and without one) and returns the other
// lines.
func guestWarnings(t *ui.Task, out string) (rest string) {
	var others []string
	for l := range strings.SplitSeq(out, "\n") {
		if w, ok := strings.CutPrefix(l, plan.WarnMarker); ok {
			t.Warn("%s", ui.Clean(w))
		} else if strings.TrimSpace(l) != "" {
			others = append(others, l)
		}
	}
	return strings.Join(others, "\n")
}

// networkNow switches the running machine's network mode live where it can
// and drops it from rs; otherwise rs keeps it (with notLive) for the next
// start. The machine's own record of its mode is left to setupMachine.
func networkNow(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, rs resize) (resize, error) {
	if rs.Network == "" {
		return rs, nil
	}
	ok, why := engine.LiveNetwork(m, rs.Network)
	if !ok {
		rs.notLive = why
		return rs, nil
	}
	from := m.Labels[engine.SettingLabel("network")]
	t.Phase("switching the network to %s", rs.Network)
	if err := netdSwitch(ctx, m, rs.Network); err != nil {
		return rs, err
	}
	t.Print(func(w io.Writer) {
		fmt.Fprintf(w, "%s  %s, applied now\n", ui.Bold(p.Name), sizeChange("network", from, rs.Network, ""))
	})
	return rs.without("network"), nil
}

// setupOf is the plan.Setup input for m at this start.
func setupOf(p *project.Project, s *settings.Settings, m *engine.Machine, pub string, userFeatures map[string][]byte) plan.Machine {
	// An outdated machine that was kept keeps its own user.
	own := *p
	own.User = userOf(p, m)
	p = &own
	// In network all and filtered, netd maps the host's 127.0.0.1 to an
	// address in the machine's subnet.
	network, alias := m.Labels[engine.SettingLabel("network")], ""
	if (network == engine.NetAll || network == engine.NetFiltered) && m.Net.Valid() {
		alias = m.Net.HostAlias().String()
	}
	mc := plan.Machine{
		User: p.User, PubKey: pub, Hostname: plan.Hostname(p),
		GitName: s.GitName, GitEmail: s.GitEmail,
		Clone:    p.Dir != "" && m.Labels[engine.SettingLabel("clone")] == "true",
		NoSudo:   noSudo(m),
		Filtered: m.Filtered(),
		Name:     p.Name, Network: network, HostAlias: alias, SSH: thisSetup().Alias(p.Name),
		Linux:        s.Linux().Name,
		UserFeatures: userFeatures,
		Logins:       s.Auth,
		NixDisk:      engine.NixOnDisk(m),
	}
	if path, err := p.SafeCustomFile(); err == nil {
		// For the machine to read (CustomFile); start checked it.
		if b, err := os.ReadFile(path); err == nil {
			mc.Custom = string(b)
		}
	}
	c := m.Caps()
	mc.Kind, mc.OwnKernel = c.Kind.String(), c.Kind == engine.KindVM
	if mc.CanNest = c.Sizes.Has(engine.SizeNested); mc.CanNest {
		// As the machine has it now: Resize changes it in place.
		mc.Nested = m.Labels[engine.SettingLabel(engine.SizeNested)] == "true"
	}
	if v, ok := m.Labels[engine.UserNSLabel]; ok {
		// Containers only: whether a feature turned user namespaces on.
		userns := v == "true"
		mc.UserNS = &userns
	}
	mc.Mounts = append(hostMounts(p), labelMounts(m.Labels[engine.SettingLabel("mounts")])...)
	if t := ui.ThemeSetting(); t == ui.ThemeDark || t == ui.ThemeLight {
		mc.Theme = t
	}
	return mc
}

// labelMounts are the mounts of the setting a machine has, by its label
// (mounts.Key: host:guest[:ro] by commas), by guest path only.
func labelMounts(key string) []plan.InfoMount {
	var ms []plan.InfoMount
	for _, v := range strings.Split(key, ",") {
		f := strings.Split(v, ":")
		if len(f) < 2 {
			continue
		}
		ms = append(ms, plan.InfoMount{Guest: f[1], ReadOnly: len(f) > 2 && f[2] == "ro"})
	}
	return ms
}

// hostMounts lists the machine's host mounts by guest path only: the host
// paths would reveal the host user and directories to the machine.
func hostMounts(p *project.Project) []plan.InfoMount {
	var ms []plan.InfoMount
	if p.Dir != "" {
		ms = append(ms, plan.InfoMount{Guest: "/work"})
	}
	return append(ms, plan.InfoMount{Guest: p.VMHome()})
}
