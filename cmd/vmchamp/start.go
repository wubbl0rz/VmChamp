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

// startFlags returns the flag set of start or scratch (name), which sets
// recreate and verbose.
func startFlags(name string) *flag.FlagSet {
	fl := newFlags(name)
	fl.BoolVar(&recreate, "recreate", false, "make the stopped machine anew on the newest base, its features\ninstalled anew; the home stays, other projects are untouched")
	fl.BoolVar(&verbose, "verbose", false, "show the whole output of the build instead of the progress line")
	return fl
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
	// A directory with no project yet: a project moved here by hand
	// (mv) may be taken over.
	task := ui.NewQuietTask(p.Name, time.Now(), io.Discard)
	p, err = takeover(ctx, hostMoveEnv(ctx, task), p)
	task.Stop()
	if err != nil {
		return err
	}
	return startProject(ctx, p, home, replace)
}

// scratch is start for a scratch machine: the one of the name given, else
// a new one, with a random name without one.
func scratch(ctx context.Context, args []string) error {
	fl := startFlags("scratch")
	parseFlags(fl, args)
	if fl.NArg() > 1 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args()[1:])
	}
	name := cmp.Or(fl.Arg(0), project.RandomName())
	if !project.ValidName(name) {
		commandError(fl.Name(), "%q is no machine name: lowercase letters, digits, - and _, at most 32", name)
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
// connects to it. replace: an outdated stopped machine is replaced without
// asking (confirmReplace), as setup asked that already.
func startProject(ctx context.Context, p *project.Project, home string, replace bool) error {
	// Before its settings are read and anything boots: no machine may
	// reach the host through p's directory or vmchamp's files.
	if err := checkPlace(ctx, p); err != nil {
		return err
	}
	// Questions first, before the progress line and its timer.
	s, err := ensureSettings(ctx, p)
	if err != nil {
		return err
	}
	// The engine of a container: recorded now if not yet, used from here.
	if path, err := p.SettingsFile(); err != nil {
		return err
	} else if err := recordEngine(ctx, p, s, path, settingsWhere(p)); err != nil {
		return err
	}
	if err := checkMountable(p, s.Clone); err != nil {
		return err
	}
	if p.Dir != "" && !s.Clone {
		// Its .git is the machine's to write: say what is new there
		// that the user's git on the host would run.
		warnGitNews(ctx, os.Stderr, p)
	}
	started := time.Now()
	engine.SetLockOwner("start " + p.Name)
	key, pub, err := runcfg.EnsureKey(home)
	if err != nil {
		return err
	}
	fs, cat, userFeatures, warn, err := projectFeatures(s)
	if err != nil {
		return err
	}
	if err := s.NoSudoConflict(func(n string) []string { return cat[n].Groups }); err != nil {
		return err
	}
	if err := s.FeatureMisfit(guest.CatalogLookup(cat)); err != nil {
		return err
	}
	ref := baseRef(p, s)
	hash := machineHash(p, s, fs)
	backend, err := engine.BackendNamed(s.Backend)
	if err != nil {
		return err
	}
	// Before a build: closed may need what the host lacks (a vm's vsock).
	if err := engine.NetworkOK(s.Backend, s.Network); err != nil {
		return err
	}
	if pf, ok := backend.(engine.Preflighter); ok {
		// Before a build too: a vm's virtiofsd's sandbox (AppArmor's
		// userns restriction).
		if err := pf.Preflight(ctx); err != nil {
			return err
		}
	}

	task := ui.NewTask(p.Name, started)
	defer task.Stop()
	if warn != nil {
		task.Warn("your features: %v", warn)
	}
	if hit := dockerNetOverlap(s.FeatureNames(), netd.HostNetworks()); len(hit) > 0 {
		task.Warn("%s (%s)", dockerNetDetail(hit), dockerNetHint)
	}
	// The engine is only needed to build the image (and make its disk),
	// not to start or enter an existing machine, nor to create a VM from
	// the base disk there is: connect only once it is, and let go of it (a
	// builder VM stops) before ssh replaces vmchamp.
	//
	// Before the engine: the lock of p's base (engine.LockBase), so that
	// two runs do not build the same base at once, nor one replace the
	// other's (buildBase), while other bases build side by side.
	var ec *engineConn
	closeEngine := func() {}
	defer func() { closeEngine() }()
	var baseUnlock func()
	lockBase := func() error {
		if baseUnlock != nil {
			return nil
		}
		u, err := engine.LockBase(ctx, task.Log(), baseOwner(p, s), s.Linux().Name)
		if err != nil {
			return err
		}
		baseUnlock = u
		prev := closeEngine
		closeEngine = func() { prev(); u() }
		return nil
	}
	engineCli := func() (*engineConn, error) {
		if ec == nil {
			if err := lockBase(); err != nil {
				return nil, err
			}
			c, done, err := connectFor(ctx, task, s.Backend)
			if err != nil {
				return nil, err
			}
			ec = c
			prev := closeEngine // the base's unlock, after the engine
			closeEngine = func() { done(); prev() }
		}
		return ec, nil
	}

	if s.Network == engine.NetFiltered {
		// netd would read it: refuse one where the machine writes now.
		if _, err := p.SafeRulesFile(); err != nil {
			return err
		}
	}
	if s.OnEngine() {
		// Before any build: an engine container machines cannot run on
		// (engine.CheckEngine), no container starts without the tun device.
		if err := engine.CheckEngine(ctx, machineDirs(p, s)...); err != nil {
			return err
		}
		if err := s.NestedContainersMisfit(guest.CatalogLookup(cat), engine.EngineCapsOf(ctx)); err != nil {
			return err
		}
	}
	// Not with the bridge stopping it, nor another start or stop.
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	defer unlock()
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
	// --recreate: m anew (refused while it runs), its features' layer too.
	var rp recreatePlan
	if recreate {
		if rp, err = planRecreate(p, m, fs.Names()); err != nil {
			return err
		}
	}
	var fresh string // the ID of the image this start built, if it did
	if fresh, err = offerRebuild(ctx, task, engineCli, p, s, ref, m); err != nil {
		return err
	}
	// A newer base is ready (self rebuild): asked as the 7-day question;
	// yes replaces m without asking again. --recreate takes it anyway.
	newerAgreed := false
	if fresh == "" && m != nil && !recreate {
		if fresh, newerAgreed, err = offerNewerBase(ctx, task, p, m); err != nil {
			return err
		}
	}
	var src *baseSource // where a new machine comes from, once known
	// newSource finds it: the base, and the features' layer on it.
	newSource := func() (*baseSource, error) {
		b, err := findBase(ctx, task, lockBase, engineCli, p, s, ref)
		if err != nil {
			return nil, err
		}
		return layerSource(ctx, task, engineCli, p, s, b, fs, cat, recreate)
	}
	// booted: this start booted or made the machine; a bridge that runs
	// already serves one that is gone (startBridge).
	booted := false
	if m != nil {
		ok := rp.replace // --recreate: asked for, no question
		if !ok {
			why, rs := replaceReasons(m, s, p.User, hash, fresh)
			if rs, err = networkNow(ctx, task, p, m, rs); err != nil {
				return err
			}
			if ok, err = settle(p, m, why, rs, replace || newerAgreed, settleActions{
				warn:        func(msg string) { task.Warn("%s", msg) },
				resize:      func(r resize) error { return r.apply(ctx, task, m) },
				confirm:     func(why []string) (bool, error) { return confirmReplace(ctx, task, p, m, why) },
				interactive: ui.Interactive(),
			}); err != nil {
				return err
			}
		}
		if ok {
			// Image first: if its build fails, the old VM is still there.
			if src, err = newSource(); err != nil {
				return err
			}
			task.Phase("removing the old machine")
			stopBridge(task, p)
			if err := engine.BackendOf(m).Down(ctx, task.Log(), p.VM()); err != nil {
				return err
			}
			m = nil
		}
	}

	if m != nil && !m.Running() {
		task.Phase("starting the machine")
		// Every start gets a fresh ssh port: the one it had may have
		// been taken while it was stopped.
		mb := engine.BackendOf(m)
		booted = true
		if err := mb.Boot(ctx, task.Log(), m); err != nil {
			return err
		}
		if m, err = mb.VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if m == nil {
			return fmt.Errorf("%s vanished right after start", p.VM())
		}
	}
	if m != nil && m.NetdDown {
		// Running, its netd gone (killed, the host's session ended): no
		// network, no ssh port until it runs again.
		task.Phase("starting its network again")
		if err := netdRestart(ctx, m); err != nil {
			return err
		}
		if m, err = engine.BackendOf(m).VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if m == nil {
			return fmt.Errorf("%s vanished while its network started", p.VM())
		}
	}
	if m != nil {
		ok, err := replaceNoSSH(p, m, func(why []string) (bool, error) { return confirmReplace(ctx, task, p, m, why) })
		if err != nil {
			return err
		}
		if ok {
			// Image first: if that fails, the old machine is still there.
			if src == nil {
				if src, err = newSource(); err != nil {
					return err
				}
			}
			task.Phase("removing the old machine")
			stopBridge(task, p)
			if err := engine.BackendOf(m).Down(ctx, task.Log(), p.VM()); err != nil {
				return err
			}
			m = nil
		}
	}
	if m == nil {
		if src == nil {
			if src, err = newSource(); err != nil {
				return err
			}
		}
		task.Phase("creating the machine")
		booted = true
		labels := src.labels(hash, ref)
		labels[engine.SettingLabel("clone")] = strconv.FormatBool(s.Clone)
		labels[engine.SettingLabel("features")] = s.Features
		labels[engine.SettingLabel("sudo")] = strconv.FormatBool(!s.NoSudo)
		labels[userLabel] = p.User
		// The home lives on the host: it survives a new machine, rm deletes it.
		homeDir, err := p.HomeDir()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(homeDir, 0o700); err != nil {
			return err
		}
		// Mounted by their real paths, the user's symlinks on the way
		// followed once, now: each boot then opens them without
		// following one (engine.checkVolumes, VMShare.Pin).
		if homeDir, err = realDir(homeDir); err != nil {
			return err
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
				return err
			}
			volumes = append(volumes, work+":/work")
		default:
			labels[engine.ProjectLabel] = p.Dir
			real, err := realDir(p.Dir)
			if err != nil {
				return err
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
			return err
		}
		// netd's rules in network filtered, also for a change to it in
		// place later (checked as SafeRulesFile at each start).
		if o.RulesFile, err = p.RulesFile(); err != nil {
			return err
		}
		switch engine.CapsOf(s.Backend).Artifact {
		case engine.ArtifactImage:
			// The container is made of the image in the engine itself, and
			// takes what the host has: no CPU limit, the backend's memory
			// limit (all but what the host keeps).
			o.Image = cmp.Or(src.image, ref)
			o.CPUs, o.MemMiB = 0, 0
			o.UserNS, o.NoNewPrivs = containerPrivs(s, cat)
			err = backend.Up(ctx, task.Log(), o)
		default:
			o.Disk, o.User = src.disk, p.User
			err = backend.Up(ctx, task.Log(), o)
		}
		if err != nil {
			return err
		}
		if m, err = backend.VM(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
		if m == nil {
			return fmt.Errorf("%s vanished right after start", p.VM())
		}
	}

	if recreate && vmBase(s) {
		// The old layer, superseded, once no machine is on it.
		engine.PruneVMBases(task.Log())
	}
	if m.VsockDown {
		task.Phase("starting its vsock device again")
		if err := engine.RestartVsockd(ctx, task.Log(), p.VM()); err != nil {
			return err
		}
	}
	task.Phase("setting up the machine")
	mb := engine.BackendOf(m)
	_, rootPub, err := rootKey()
	if err != nil {
		return err
	}
	if err := setupMachine(ctx, task, p, s, m, pub, rootPub, userFeatures); err != nil {
		return err
	}

	closeEngine()
	closeEngine = func() {}
	if !m.HasSSH() {
		// Only a machine made just now: an old one was replaced above.
		return fmt.Errorf("%s has no ssh port, made just now: its backend mapped none", p.VM())
	}
	task.Phase("waiting for ssh")
	if err := engine.WaitSSH(ctx, m, 60*time.Second); err != nil {
		return err
	}
	conf, err := writeSSHConfig(p, home, m, key, s.SSHAgent)
	if err != nil {
		return err
	}
	ensureInclude(task, p, home)
	// Before the clone: it may want the network.
	if err := startNetwork(ctx, task, p, m, mb, func() { ensureBridge(task, p, booted) }); err != nil {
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
		fmt.Println(rp.result(p.Name))
	}
	fmt.Printf("%s  ready in %s %s %s\n", ui.Bold(p.Name), ui.Dur(task.Elapsed()), ui.Dim("·"), ui.Cyan("ssh "+p.Name))
	if !ui.Interactive() {
		// Run from a script: no terminal for the session.
		return nil
	}
	return execSSH(conf, p.Name, p.Dir == "")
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
