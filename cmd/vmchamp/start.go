package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// machineHash is plan.MachineHash of p's machine with s and its features
// fs.
func machineHash(p *project.Project, s *settings.Settings, fs plan.FeatureSet) string {
	return plan.MachineHash(p, s.Linux(), s.Image(), vmBase(s), fs)
}

// startYes (start --yes, -y) is the answer yes to each question start
// would ask: an old or newer base rebuilt, an outdated machine replaced.
var startYes bool

// startNo (start --no) is the answer no to each of them: the machine
// stays as it is, and start says what would change it (the hints it gave
// without a terminal before it asked there). The bridge's start after a
// reboot inside passes it (startAgain).
var startNo bool

// startAnswer is the answer start's flags give its questions.
func startAnswer() answer {
	switch {
	case startYes:
		return answerYes
	case startNo:
		return answerNo
	}
	return answerAsk
}

// checkAnswer refuses cmd (start or scratch) given both --yes and --no.
func checkAnswer(cmd string) {
	if startYes && startNo {
		commandError(cmd, "--yes and --no: give one of them")
	}
}

// detach (start --detach, -d): no ssh session, start ends at the ready
// line. Without it and without a terminal for the session, start refuses
// (needSession).
var detach bool

// startFlags returns the flag set of start or scratch (name), which sets
// recreate, verbose, startYes, startNo and detach.
func startFlags(name string) *flag.FlagSet {
	fl := newFlags(name)
	fl.BoolVar(&recreate, "recreate", false, "rebuild the machine on the newest base; keep the home")
	fl.BoolVar(&verbose, "verbose", false, "show the full build output")
	fl.BoolVar(&detach, "detach", false, "start it, no ssh session")
	fl.BoolVar(&detach, "d", false, "")
	fl.BoolVar(&startYes, "yes", false, "do not ask")
	fl.BoolVar(&startYes, "y", false, "")
	fl.BoolVar(&startNo, "no", false, "answer no to each question: keep the machine as it is")
	return fl
}

// sessionExec is start's ssh session (execSSH); tests replace it.
var sessionExec = execSSH

// needSession refuses cmd (start or scratch) without --detach when there
// is no terminal for its ssh session: it never skips the session on its
// own.
func needSession(cmd string) error {
	if detach || canAsk() {
		return nil
	}
	return fmt.Errorf("%s opens an ssh session, and there is no terminal for it: pass --detach to start the machine without one", cmd)
}

func start(ctx context.Context, args []string) error {
	return startArgs(ctx, args, false)
}

// startArgs is start; replace tells that replacing an outdated machine is
// agreed already (setup asked), so it does not ask again.
func startArgs(ctx context.Context, args []string, replace bool) error {
	p, home, err := load(ctx, startFlags("start"), args)
	if err != nil {
		return err
	}
	checkAnswer("start")
	if err := needSession("start"); err != nil {
		return err
	}
	return startProject(ctx, p, home, replace)
}

// scratch is start for a scratch machine: the one of the name given, else
// a new one, with a random name without one.
func scratch(ctx context.Context, args []string) error {
	fl := startFlags("scratch")
	parseInterspersed(fl, args)
	if fl.NArg() > 1 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args()[1:])
	}
	name := cmp.Or(fl.Arg(0), project.RandomName())
	if !project.ValidName(name) {
		commandError(fl.Name(), "%q is no machine name: lowercase letters, digits, - and _, at most 32", name)
	}
	checkAnswer("scratch")
	if err := needSession("scratch"); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return startProject(ctx, project.Scratch(name), home, false)
}

// lockMachine takes p's MachineLockFile, waiting (and saying so on t) while
// another start, stop or the bridge holds it. The lock does not outlive
// the process, nor go along to ssh when start becomes it.
func lockMachine(ctx context.Context, t *ui.Task, p *project.Project) (unlock func(), err error) {
	path, err := p.MachineLockFile()
	if err != nil {
		return nil, err
	}
	return engine.LockFile(ctx, path, func(ahead int) {
		ui.Sub(t.Log(), "another vmchamp%s starts or stops %s, waiting for it%s", engine.HolderText(path), p.Name, engine.AheadText(ahead))
	})
}

// startProject starts p's machine, building and creating what it needs, and
// connects to it (not with --detach). replace: an outdated stopped
// machine is replaced without asking (confirmReplace), as setup asked
// that already; startYes answers yes to each question, startNo no.
func startProject(ctx context.Context, p *project.Project, home string, replace bool) error {
	s, err := startSettings(ctx, p)
	if err != nil {
		return err
	}
	started := time.Now()
	st := &starter{ctx: ctx, p: p, home: home, replace: replace, s: s, closeEngine: func() {}}
	warn, err := st.prepare()
	if err != nil {
		return err
	}

	st.task = ui.NewTask(p.Name, started)
	defer st.task.Stop()
	if warn != nil {
		st.task.Warn("your features: %v", warn)
	}
	if hit := dockerNetOverlap(s.FeatureNames(), netd.HostNetworks()); len(hit) > 0 {
		st.task.Warn("%s (%s)", dockerNetDetail(hit), dockerNetHint)
	}
	// The engine is only needed to build the image (and make its disk),
	// not to start or enter an existing machine, nor to create a VM from
	// the base disk there is: connect only once it is (engineCli), and let
	// go of it (a builder VM stops) before ssh replaces vmchamp.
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

// starter is what the steps of startProject share: the project, its
// settings, and what start found, made and holds of them so far.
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

	// The engine, once connected (engineCli), and the lock of p's base;
	// closeEngine lets go of both.
	ec          *engineConn
	baseUnlock  func()
	closeEngine func()

	rp          recreatePlan // --recreate's
	fresh       string       // the ID of the image this start built, if it did
	newerAgreed bool         // a newer base is agreed to (offerNewerBase)
	src         *baseSource  // where a new machine comes from, once known
	// booted: this start booted or made the machine; a bridge that runs
	// already serves one that is gone (startBridge).
	booted bool
	m      *engine.Machine // p's machine, nil while there is none
}

// startSettings checks p's place, reads (or asks) its settings and
// records the engine of a container, before the progress line and its
// timer.
func startSettings(ctx context.Context, p *project.Project) (*settings.Settings, error) {
	// Before its settings are read and anything boots: no machine may
	// reach the host through p's directory or vmchamp's files.
	if err := checkPlace(ctx, p); err != nil {
		return nil, err
	}
	// Questions first, before the progress line and its timer.
	s, err := ensureSettings(ctx, p)
	if err != nil {
		return nil, err
	}
	// The engine of a container: recorded now if not yet, used from here.
	if path, err := p.SettingsFile(); err != nil {
		return nil, err
	} else if err := recordEngine(ctx, p, s, path, settingsWhere(p)); err != nil {
		return nil, err
	}
	if err := checkMountable(p, s.Clone); err != nil {
		return nil, err
	}
	if p.Dir != "" && !s.Clone {
		// Its .git is the machine's to write: say what is new there
		// that the user's git on the host would run.
		warnGitNews(ctx, os.Stderr, p)
	}
	return s, nil
}

// prepare gets the ssh key, the features, the base's ref, the machine's
// hash and the backend, and checks the settings against them and the
// host, before anything builds. warn is what is wrong with the user's
// features, not fatal.
func (st *starter) prepare() (warn, err error) {
	p, s := st.p, st.s
	engine.SetLockOwner("start " + p.Name)
	if st.key, st.pub, err = runcfg.EnsureKey(st.home); err != nil {
		return nil, err
	}
	if st.fs, st.cat, st.userFeatures, warn, err = projectFeatures(s); err != nil {
		return nil, err
	}
	if err := s.NoSudoConflict(func(n string) []string { return st.cat[n].Groups }); err != nil {
		return nil, err
	}
	if err := s.FeatureMisfit(guest.CatalogLookup(st.cat)); err != nil {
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
		// Before a build too: a vm's virtiofsd's sandbox (AppArmor's
		// userns restriction).
		if err := pf.Preflight(st.ctx); err != nil {
			return nil, err
		}
	}
	return warn, nil
}

// lockBase takes the lock of p's base (engine.LockBase), once, so that
// two runs do not build the same base at once, nor one replace the
// other's (buildBase), while other bases build side by side.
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

// engineCli connects to the engine once it is needed, after the lock of
// p's base (lockBase).
func (st *starter) engineCli() (*engineConn, error) {
	if st.ec == nil {
		if err := st.lockBase(); err != nil {
			return nil, err
		}
		c, done, err := connectFor(st.ctx, st.task, st.s.Backend)
		if err != nil {
			return nil, err
		}
		st.ec = c
		prev := st.closeEngine // the base's unlock, after the engine
		st.closeEngine = func() { done(); prev() }
	}
	return st.ec, nil
}

// checkHost refuses a rules file the machine writes now (network
// filtered) and an engine container machines cannot run on.
func (st *starter) checkHost() error {
	p, s := st.p, st.s
	if s.Network == engine.NetFiltered {
		// netd would read it: refuse one where the machine writes now.
		if _, err := p.SafeRulesFile(); err != nil {
			return err
		}
	}
	if s.OnEngine() {
		// Before any build: an engine container machines cannot run on
		// (engine.CheckEngine), no container starts without the tun device.
		if err := engine.CheckEngine(st.ctx, machineDirs(p, s)...); err != nil {
			return err
		}
		if err := s.NestedContainersMisfit(guest.CatalogLookup(st.cat), engine.EngineCapsOf(st.ctx)); err != nil {
			return err
		}
	}
	return nil
}

// findMachine looks for p's machine (st.m), checks that it may be
// started, and offers a base that is old or newer (st.fresh).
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
	// --recreate: m anew (refused while it runs), its features' layer too.
	if recreate {
		if st.rp, err = planRecreate(p, m, st.fs.Names()); err != nil {
			return err
		}
	}
	if st.fresh, err = offerRebuild(ctx, task, st.engineCli, p, s, st.ref, m, startAnswer()); err != nil {
		return err
	}
	// A newer base is ready (self rebuild): asked as the 7-day question;
	// yes replaces m without asking again. --recreate takes it anyway.
	if st.fresh == "" && m != nil && !recreate {
		if st.fresh, st.newerAgreed, err = offerNewerBase(ctx, task, p, m, startAnswer()); err != nil {
			return err
		}
	}
	return nil
}

// newSource finds where a new machine comes from: the base, and the
// features' layer on it.
func (st *starter) newSource() (*baseSource, error) {
	b, err := findBase(st.ctx, st.task, st.lockBase, st.engineCli, st.p, st.s, st.ref)
	if err != nil {
		return nil, err
	}
	return layerSource(st.ctx, st.task, st.engineCli, st.p, st.s, b, st.fs, st.cat, recreate)
}

// replaceOld removes p's machine, for a new one from st.src (found
// first: if that fails, the old machine is still there).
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

// replaceOutdated settles p's machine with its settings, if there is one:
// resized or switched in place, or replaced (after a question, unless
// --recreate or startProject's replace).
func (st *starter) replaceOutdated() error {
	ctx, task, p, m := st.ctx, st.task, st.p, st.m
	if m == nil {
		return nil
	}
	ok := st.rp.replace // --recreate: asked for, no question
	if !ok {
		why, rs := replaceReasons(m, st.s, p.User, st.hash, st.fresh)
		var err error
		if rs, err = networkNow(ctx, task, p, m, rs); err != nil {
			return err
		}
		if ok, err = settle(p, m, why, rs, st.replace || st.newerAgreed, settleActions{
			warn:    func(msg string) { task.Warn("%s", msg) },
			resize:  func(r resize) error { return r.apply(ctx, task, m) },
			confirm: func(why []string) (bool, error) { return confirmReplace(ctx, task, p, m, why, startAnswer()) },
			keep:    startAnswer() == answerNo,
		}); err != nil {
			return err
		}
	}
	if ok {
		return st.replaceOld()
	}
	return nil
}

// wake boots p's stopped machine, starts its netd again if it is gone,
// and replaces one without ssh (after a question).
func (st *starter) wake() error {
	ctx, task, p := st.ctx, st.task, st.p
	var err error
	if st.m != nil && !st.m.Running() {
		task.Phase("starting the machine")
		// Every start gets a fresh ssh port: the one it had may have
		// been taken while it was stopped.
		mb := engine.BackendOf(st.m)
		st.booted = true
		if err := mb.Boot(ctx, task.Log(), st.m); err != nil {
			return err
		}
		if st.m, err = mb.VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if st.m == nil {
			return fmt.Errorf("%s vanished right after start", p.VM())
		}
	}
	if st.m != nil && st.m.NetdDown {
		// Running, its netd gone (killed, the host's session ended): no
		// network, no ssh port until it runs again.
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
		ok, err := replaceNoSSH(p, m, func(why []string) (bool, error) { return confirmReplace(ctx, task, p, m, why, startAnswer()) })
		if err != nil {
			return err
		}
		if ok {
			return st.replaceOld()
		}
	}
	return nil
}

// create makes p's machine from st.src, found now if not yet.
func (st *starter) create() error {
	ctx, task, p, s := st.ctx, st.task, st.p, st.s
	if st.src == nil {
		var err error
		if st.src, err = st.newSource(); err != nil {
			return err
		}
	}
	task.Phase("creating the machine")
	st.booted = true
	o, err := st.upOptions()
	if err != nil {
		return err
	}
	switch engine.CapsOf(s.Backend).Artifact {
	case engine.ArtifactImage:
		// The container is made of the image in the engine itself, and
		// takes what the host has: no CPU limit, the backend's memory
		// limit (all but what the host keeps).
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

// upOptions are the engine.UpOptions of p's new machine, but for what
// its backend's artifact sets (create): its labels, mounts and sizes.
// The home is made on the host if it is not there.
func (st *starter) upOptions() (engine.UpOptions, error) {
	p, s := st.p, st.s
	labels := st.src.labels(st.hash, st.ref)
	labels[engine.SettingLabel("clone")] = strconv.FormatBool(s.Clone)
	labels[engine.SettingLabel("features")] = s.Features
	labels[engine.SettingLabel("sudo")] = strconv.FormatBool(!s.NoSudo)
	labels[userLabel] = p.User
	// The home lives on the host: it survives a new machine, rm deletes it.
	homeDir, err := p.HomeDir()
	if err != nil {
		return engine.UpOptions{}, err
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return engine.UpOptions{}, err
	}
	// Mounted by their real paths, the user's symlinks on the way
	// followed once, now: each boot then opens them without
	// following one (engine.checkVolumes, VMShare.Pin).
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
	o := engine.UpOptions{
		Name: p.VM(), Hostname: plan.Hostname(p), Labels: labels, Volumes: volumes,
		CPUs: s.CPUs, MemMiB: s.MemMiB, DiskGiB: s.DiskGiB, Nested: s.Nested, Balloon: s.Balloon, Network: s.Network,
	}
	// netd's refusals (vm; a container on netd's network).
	if o.DenyLog, err = p.BridgeLogFile(); err != nil {
		return engine.UpOptions{}, err
	}
	// netd's rules in network filtered, also for a change to it in
	// place later (checked as SafeRulesFile at each start).
	if o.RulesFile, err = p.RulesFile(); err != nil {
		return engine.UpOptions{}, err
	}
	return o, nil
}

// setUp prunes a superseded layer (--recreate), starts a vsock device
// that is gone, and sets up the running machine (setupMachine).
func (st *starter) setUp() error {
	if recreate && vmBase(st.s) {
		// The old layer, superseded, once no machine is on it.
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
	return setupMachine(st.ctx, st.task, st.p, st.s, st.m, st.pub, rootPub, st.userFeatures)
}

// connect lets go of the engine, waits for ssh, writes p's ssh config,
// starts the network and clones /work, says it is ready, and becomes
// ssh into the machine (not with --detach).
func (st *starter) connect() error {
	ctx, task, p, m := st.ctx, st.task, st.p, st.m
	st.closeEngine()
	st.closeEngine = func() {}
	if !m.HasSSH() {
		// Only a machine made just now: an old one was replaced above.
		return fmt.Errorf("%s has no ssh port, made just now: its backend mapped none", p.VM())
	}
	task.Phase("waiting for ssh")
	if err := engine.WaitSSH(ctx, m, 60*time.Second); err != nil {
		return err
	}
	conf, err := writeSSHConfig(p, st.home, m, st.key, st.s.SSHAgent)
	if err != nil {
		return err
	}
	ensureInclude(task, p, st.home)
	// Before the clone: it may want the network.
	if err := startNetwork(ctx, task, p, m, engine.BackendOf(m), func() { ensureBridge(task, p, st.booted) }); err != nil {
		return err
	}
	if p.Dir != "" && m.Labels[engine.SettingLabel("clone")] == "true" {
		// As the machine was made, not as setup says now: a running one
		// stays as it is (outdated).
		if err := cloneRepo(ctx, task, p, conf); err != nil {
			return fmt.Errorf("cloned /work: %w", err)
		}
	}

	task.Stop()
	if recreate {
		fmt.Println(st.rp.result(p.Name))
	}
	fmt.Printf("%s  ready in %s %s %s\n", ui.Bold(p.Name), ui.Dur(task.Elapsed()), ui.Dim("·"), ui.Cyan("ssh "+runcfg.Alias(p.Name)))
	if detach {
		return nil
	}
	return sessionExec(conf, runcfg.Alias(p.Name), p.Dir == "")
}

// setupMachine runs plan.Setup in p's running machine m, as start does
// at every start, of the settings s, the ssh public key pub and root's
// rootPub.
func setupMachine(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine, pub, rootPub string, userFeatures map[string][]byte) error {
	mc := setupOf(p, s, m, pub, userFeatures)
	mc.RootPubKey = rootPub
	if st, ok := netdState(ctx, m); ok && st.Timed() {
		// The machine tells by its clock when it ends.
		mc = withTimed(mc, m, st)
	}
	if err := engine.Sh(ctx, engine.BackendOf(m), t.Log(), m.Name, plan.Setup(mc)); err != nil {
		return fmt.Errorf("setting up the machine: %w", err)
	}
	return nil
}

// networkNow switches p's running machine m to the network mode of rs
// at once, where it can (engine.LiveNetwork), and says so on t ("network
// filtered → internet, applied now"); it returns rs without it then.
// Else rs keeps it, with why not (resize.notLive), for its next start.
// The machine's own record of its mode (vmchamp-info, the prompt) is
// the caller's: Setup (setupMachine) writes it.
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

// setupOf is what plan.Setup sets up in p's machine m at this start, of
// the settings s and the ssh public key pub.
func setupOf(p *project.Project, s *settings.Settings, m *engine.Machine, pub string, userFeatures map[string][]byte) plan.Machine {
	// The machine's own user, which an outdated one kept keeps.
	own := *p
	own.User = userOf(p, m)
	p = &own
	// In network all and filtered (for rules for host) netd gives the
	// host's 127.0.0.1 an address of the machine's subnet (m.Net;
	// unknown: none).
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
		Name:     p.Name, Network: network, HostAlias: alias,
		Linux:        s.Linux().Name,
		UserFeatures: userFeatures,
	}
	c := m.Caps()
	mc.Kind, mc.OwnKernel = c.Kind.String(), c.Kind == engine.KindVM
	if mc.CanNest = c.Sizes.Has(engine.SizeNested); mc.CanNest {
		// As the machine has it now (Resize changes it in place).
		mc.Nested = m.Labels[engine.SettingLabel(engine.SizeNested)] == "true"
	}
	if v, ok := m.Labels[engine.UserNSLabel]; ok {
		// A container's: whether a feature had them turned on.
		userns := v == "true"
		mc.UserNS = &userns
	}
	mc.Mounts = hostMounts(p)
	if t := ui.ThemeSetting(); t == ui.ThemeDark || t == ui.ThemeLight {
		mc.Theme = t
	}
	return mc
}

// hostMounts are the dirs of p's machine from the host, as Up mounts
// them (/work: the project dir, or with clone the repo in its home dir;
// the home): the machine's paths only. Where they are on the host names
// the host user and their dirs, which the machine does not need to know
// (audit VV-5).
func hostMounts(p *project.Project) []plan.InfoMount {
	var ms []plan.InfoMount
	if p.Dir != "" {
		ms = append(ms, plan.InfoMount{Guest: "/work"})
	}
	return append(ms, plan.InfoMount{Guest: p.VMHome()})
}
