// vmchamp runs a dev machine for the project in the current directory and
// connects to it with ssh. No Dockerfile: the machine is a Debian base with
// your user, and the features setup chose install whatever else the project
// needs. What the machine gets (CPUs, memory, git
// identity, …) vmchamp setup asks, the first start runs it; start then builds
// another image or replaces the machine when that changes. All projects
// share the image; what differs, start puts into each machine with its
// backend's exec (ssh for a VM, the engine's for a container).
//
// The output is quiet when all goes well: a command that works a while
// shows one line that redraws (ui.Task) and leaves one line of what came
// of it. Only a warning or what the user is to do stays besides; the
// settings and the state of the machine are for vmchamp status.
//
// The project commands take a machine name (vmchamp ls) or a project
// directory (default: the current one), see target. A scratch machine
// (vmchamp scratch) has no directory and mounts nothing.
//
//	vmchamp start       start the machine (building it if needed) and connect
//	vmchamp scratch     the same for a scratch machine
//	vmchamp ls          all machines, with their project directory
//	vmchamp status      the machine, its settings, what runs; what is wrong on the host
//	vmchamp setup       ask the settings again
//	vmchamp stop        stop the machine, it keeps everything
//	vmchamp rm          remove the machine, its settings, rules and home [--all] [--leftovers]
//	vmchamp completion  bash|zsh|fish
//
// Images are built on the host's container engine, or, without one, in a
// builder VM (see engine.Connect).
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// aliases are other names of commands: main and completion take them.
var aliases = map[string]string{"ps": "ls", "list": "ls"}

func main() {
	// PID 1 of the builder bootstrap's initramfs.
	if engine.IsInit() {
		engine.Init()
	}
	cmds := map[string]func(context.Context, []string) error{
		"start":      start,
		"scratch":    scratch,
		"ls":         ls,
		"status":     status,
		"self":       self,
		"logs":       logs,
		"setup":      setup,
		"stop":       stop,
		"pull":       pull,
		"rm":         rm,
		"move":       moveCmd,
		"filter":     filter,
		"network":    network,
		"features":   features,
		"completion": completion,
		"skill":      runSkill,
		"unattended": unattended, // for programs: only its own help page
		// only its own help page: start and status print the line
		"apparmor-profile": runAppArmorProfile,
		// hidden for now: only its own help page
		"fork": forkCmd,
		// hidden, not in docs: vmchamp's own commands (internalCommands),
		// replaced by the one it names below
		"internal": nil,
	}
	args := os.Args[1:]
	// Other names of a command, for help too (vmchamp help ps).
	for i := 0; i < min(len(args), 2); i++ {
		if a, ok := aliases[args[i]]; ok && (i == 0 || args[0] == "help") {
			args[i] = a
		}
	}
	switch {
	case len(args) == 0:
		overview(os.Stderr)
		os.Exit(2)
	case isHelp(args[0]):
		overview(os.Stdout)
		return
	case args[0] == "help":
		// vmchamp help [command [subcommand ...]]
		if len(args) == 1 {
			overview(os.Stdout)
			return
		}
		name := strings.Join(args[1:], " ")
		if isHelp(args[1]) || name == "help" {
			// help's own pages: --help the short one, help help the full one.
			helpFull = name == "help"
			commandHelp(os.Stdout, "help", nil)
			return
		}
		if _, ok := pages[name]; !ok {
			usageError("unknown command %q", name)
		}
		// The command prints its page when asked for help, as for
		// --help, but the full one; a subcommand's is a section of it,
		// which it opens at.
		helpFull = true
		if len(args) > 2 {
			helpAt = strings.Join(args[2:], " ")
		}
		args = []string{args[1], "--help"}
	case args[0] == "--version":
		fmt.Println("vmchamp " + version.String())
		return
	case strings.HasPrefix(args[0], "-"):
		usageError("unknown option %s: options go after the command, as in vmchamp status --verbose", args[0])
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		usageError("unknown command %q", args[0])
	}
	if err := notAsRoot(args[0], args[1:]); err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(1)
	}
	if args[0] == "internal" {
		// From here on args[0] is the internal command's name.
		cmd, args = internalCommand(args[1:])
	}
	// The commands on the host use the cache dir: only the user's (0700),
	// or none. Not completion, skill, self config (it reads its file
	// itself: edit fixes one that does not read), help, self upgrade (also
	// as root), or what runs in a machine (inGuest). They all may connect
	// to an engine: a $VMCHAMP_ENGINE they do not take is refused first.
	if args[0] != "completion" && args[0] != "complete" && args[0] != "skill" && !selfConfigArgs(args[0], args[1:]) && !inGuest[args[0]] && !selfUpgradeArgs(args[0], args[1:]) && !slices.ContainsFunc(args[1:], isHelp) {
		if err := engine.CheckEngineEnv(); err != nil {
			ui.Problem(os.Stderr, ui.KindError, err.Error(), "unset "+engine.EngineEnv+" · or export "+engine.EngineEnv+"="+engine.EngineEnvVM)
			os.Exit(1)
		}
		if err := engine.SecureCacheRoot(); err != nil {
			ui.Error(os.Stderr, err)
			os.Exit(1)
		}
		if err := loadConfig(); err != nil {
			ui.Error(os.Stderr, err)
			os.Exit(1)
		}
	}
	if inGuest[args[0]] {
		guestTheme()
	}
	ctx, cancel := commandContext()
	defer cancel()
	if err := cmd(ctx, args[1:]); err != nil {
		if ctx.Err() != nil {
			// Ctrl+C (or SIGTERM, SIGHUP): whatever error it caused says less.
			ui.Error(os.Stderr, errors.New("interrupted"))
			os.Exit(130)
		}
		ui.Error(os.Stderr, err)
		os.Exit(1)
	}
}

// loadConfig reads vmchamp's config (project.ConfigFile, package config)
// for the commands on the host: the machine user's name, the sandbox of
// the virtiofsd of vm machines.
func loadConfig() error {
	path, err := project.ConfigFile()
	if err != nil {
		return err
	}
	b, err := config.ReadFile(path)
	if err != nil {
		return err
	}
	c, err := config.Parse(b)
	if err != nil {
		return fmt.Errorf("%s: %w (%s fixes it)", path, err, ui.Cyan("vmchamp self config edit"))
	}
	project.UserName = c.User
	engine.VirtiofsdSandbox = c.VirtiofsdSandbox
	ui.SetTheme(c.Theme)
	return nil
}

// load parses the flags and finds the project the argument names
// (target), the current directory's without one. A request for help
// prints the command's help page and exits.
func load(ctx context.Context, fl *flag.FlagSet, args []string) (*project.Project, string, error) {
	parseFlags(fl, args)
	if fl.NArg() > 1 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args()[1:])
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	p, err := target(ctx, fl.Arg(0))
	if err != nil {
		return nil, "", err
	}
	engine.SetLockOwner(fl.Name() + " " + p.Name)
	return p, home, nil
}

// target is the project arg names. Something no machine can be called
// (with a / or ., or "": the current directory) is a directory; else it
// is the machine of that name (vmchamp ls), else a directory of that
// name, else a scratch machine that has settings but no machine yet.
func target(ctx context.Context, arg string) (*project.Project, error) {
	p, err := findTarget(ctx, arg)
	if err == nil {
		// From here on its machine's engine, whatever DOCKER_HOST says.
		useSavedEngine(p)
	}
	return p, err
}

// findTarget is target's project.
func findTarget(ctx context.Context, arg string) (*project.Project, error) {
	if arg == "" || !project.ValidName(arg) {
		return findProject(cmp.Or(arg, "."))
	}
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return nil, err
	}
	sp := project.Scratch(arg)
	if i := slices.IndexFunc(ms, func(m engine.Machine) bool { return m.Name == sp.VM() }); i >= 0 {
		dir := ms[i].Labels[engine.ProjectLabel]
		if dir == "" {
			// A scratch machine, or one of no vmchamp: rm can remove it.
			return sp, nil
		}
		if project.NotOurs(dir) {
			// On an engine shared with other host users.
			return nil, fmt.Errorf("the machine %s is another user's (its project %s is not yours to read)", arg, dir)
		}
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			// The directory is gone, the machine not: rm can remove it.
			return withSavedName(project.At(dir))
		}
		return findProject(dir)
	}
	if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
		return findProject(arg)
	}
	if path, err := sp.SettingsFile(); err == nil {
		if _, err := os.Stat(path); err == nil {
			return sp, nil
		}
	}
	return nil, fmt.Errorf("no machine or directory %s: vmchamp ls lists the machines, %s makes a scratch one", arg, ui.Cyan("vmchamp scratch "+arg))
}

// findProject is project.Find with the name setup gave the machine. A
// settings file it cannot read is for ensureSettings to report.
func findProject(dir string) (*project.Project, error) {
	p, err := project.Find(dir)
	if err != nil {
		return nil, err
	}
	return withSavedName(p)
}

// withSavedName is p with the machine name its settings give, if any.
func withSavedName(p *project.Project) (*project.Project, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	if s, err := settings.Load(path); err == nil && s != nil && s.Name != "" {
		p.Name = s.Name
	}
	return p, nil
}

// projectArgs are the arguments for which load finds p again.
func projectArgs(p *project.Project) []string {
	return []string{cmp.Or(p.Dir, p.Name)}
}

// parseFlags parses args with fl; a wrong option is a commandError. A
// request for help prints the command's help page and exits.
func parseFlags(fl *flag.FlagSet, args []string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if isHelp(a) {
			// The page of the command, or of a subcommand the words
			// name (features test --help).
			if name := helpName(fl.Name(), args); name != fl.Name() {
				commandHelp(os.Stdout, name, nil)
			} else {
				fl.SetOutput(os.Stdout)
				fl.Usage()
			}
			os.Exit(0)
		}
	}
	if err := fl.Parse(args); err != nil {
		commandError(fl.Name(), "%s", flagError(err))
	}
}

// imageLabel records on a VM the ID of the base image it was made from, so
// that start replaces a VM once it built a newer image (the 7-day
// question), and knows a newer base (self rebuild) from it.
const imageLabel = "vmchamp.image"

// builtLabel records on a VM when its base image was built (RFC 3339), for
// the hint to rebuild an old one.
const builtLabel = "vmchamp.built"

// engineLabel records on a VM the engine its base image is of
// (engine.BaseEngine): only a newer image of that engine outdates it.
const engineLabel = "vmchamp.engine"

// machineBase returns the record of ref of m's engine (engineLabel), and
// that engine. A machine without the label has none: its engine is
// unknown.
func machineBase(m *engine.Machine, ref string) (eng string, b engine.Base, ok bool) {
	e := m.Labels[engineLabel]
	if e == "" {
		return "", engine.Base{}, false
	}
	b, ok = engine.LookupBase(e, ref)
	return e, b, ok
}

// refLabel records on a machine the base image reference it was made of
// (baseRef then): a new vmchamp with other base instructions has another
// ref, which does not outdate the machine (plan.MachineRev does).
const refLabel = "vmchamp.ref"

// userLabel records on a machine its user's name (project.UserName then):
// another name in vmchamp's config is a new machine (replaceReasons).
const userLabel = "vmchamp.user"

// userOf is the user of p's machine m: the name it was made with
// (userLabel), its own until start replaces it (an outdated machine
// kept, without a terminal); p's for a machine without the label.
func userOf(p *project.Project, m *engine.Machine) string {
	if m != nil && m.Labels[userLabel] != "" {
		return m.Labels[userLabel]
	}
	return p.User
}

// machineHash is plan.MachineHash of p's machine with s and its features
// fs.
func machineHash(p *project.Project, s *settings.Settings, fs plan.FeatureSet) string {
	return plan.MachineHash(p, s.Linux(), s.Image(), vmBase(s), fs)
}

// stdin is shared by all questions: two buffered readers on it would each
// swallow the other's answers.
var stdin = bufio.NewReader(os.Stdin)

// verbose is the --verbose of start and scratch: the whole output of a
// build as it comes, instead of the progress line.
var verbose bool

// recreate is the --recreate of start and scratch: this project's
// machine anew, its features installed anew, on the newest base.
var recreate bool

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

// tildeHome is path with home ("" none) as ~.
func tildeHome(path, home string) string {
	if home == "" || home == "/" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, strings.TrimSuffix(home, "/")+"/"); ok {
		return "~/" + rest
	}
	return path
}

// replaceReasons says in a few words why m no longer is what the project
// asks for and needs a new machine, nothing if it does not; and what of
// it a stopped machine takes without a new one (rs). Another hash
// (plan.MachineHash: setup's Linux, the host's timezone or
// locale, plan.MachineRev) or fresh (the image start just built, or
// the newer base start was told to rebuild it on; "" if none), a
// smaller disk or another setting the backend cannot change in place
// (engine.Resizable) mean a new machine. CPUs, memory, a larger disk,
// the network mode, and on vm nested, do not: the backend's Resize
// changes them. The ssh key and git identity do not either: start gives
// every machine the current ones (plan.Setup). Nor does a new vmchamp
// whose base differs, as long as plan.MachineRev stays. Another user
// name (user, vmchamp's config; userLabel) says so: the hash has it too.
func replaceReasons(m *engine.Machine, s *settings.Settings, user, hash, fresh string) (why []string, rs resize) {
	if m.Backend != s.Backend {
		// Another backend makes it anew: what it says beside does not matter.
		return []string{"backend changed to " + s.Backend}, resize{}
	}
	if c := m.Caps(); c.RevLabel != "" && m.Labels[c.RevLabel] != c.Rev {
		// The backend's of an older vmchamp (Docker's keeps CAP_SYS_ADMIN).
		why = append(why, c.Noun+" of an older vmchamp")
	}
	userChanged := m.Labels[userLabel] != "" && m.Labels[userLabel] != user
	if userChanged {
		why = append(why, "user name "+m.Labels[userLabel]+" → "+user)
	}
	if m.Labels[plan.HashLabel] != hash {
		if !userChanged {
			why = append(why, "a feature's manifest or the base changed")
		}
	} else if fresh != "" && m.Labels[imageLabel] != fresh {
		why = append(why, "newer image")
	}
	var differ []string
	vm := s.VM() // a container's has no sizes
	for _, k := range slices.Sorted(maps.Keys(vm)) {
		got, ok := m.Labels[engine.SettingLabel(k)]
		if !ok && k == "clone" {
			got = "false" // from before setup asked
		}
		want := vm[k]
		if got == want {
			continue
		}
		// A label missing (or no number) is old 0: Resize sets it anew.
		old, _ := strconv.Atoi(got)
		n, _ := strconv.Atoi(want)
		switch {
		case !engine.Resizable(s.Backend, k):
			// The network or whatever else: the backend cannot change it.
			differ = append(differ, k)
		case k == "cpus":
			rs.CPUs = n
			rs.what = append(rs.what, sizeChange("cpus", got, want, ""))
		case k == "memory":
			rs.MemMiB = n
			rs.what = append(rs.what, sizeChange("memory", got, want, " MiB"))
		case k == "disk":
			if n < old {
				why = append(why, fmt.Sprintf("disk smaller, %s → %s GiB: a disk only grows, a smaller one is a new machine", got, want))
				continue
			}
			rs.DiskGiB = n
			rs.what = append(rs.what, sizeChange("disk", got, want, " GiB"))
		case k == "nested":
			nested := s.Nested
			rs.Nested = &nested
			rs.what = append(rs.what, sizeChange("nested", got, want, ""))
		case k == "balloon":
			balloon := s.Balloon
			rs.Balloon = &balloon
			rs.what = append(rs.what, sizeChange("balloon", got, want, ""))
		case k == "network":
			rs.Network = want
			rs.what = append(rs.what, sizeChange("network", got, want, ""))
		default:
			differ = append(differ, k)
		}
	}
	if len(differ) > 0 {
		why = append(why, strings.Join(differ, ", ")+" changed")
	}
	return why, rs
}

// resize is what of a machine's settings changed that its backend's
// Resize applies to it, stopped, without a new machine (replaceReasons,
// engine.Resizable).
type resize struct {
	CPUs, MemMiB, DiskGiB int    // the new values; 0: unchanged
	Nested, Balloon       *bool  // nil: unchanged
	Network               string // the network mode (vm; a container on netd's); "": unchanged
	// notLive says why the network mode does not change at once in the
	// running machine (engine.LiveNetwork), "" if it does or is not
	// running.
	notLive string
	// what says each change, e.g. "cpus 2 → 4".
	what []string
}

func (r resize) any() bool { return len(r.what) > 0 }

// restarts is what of r the running machine m takes only with a new
// start: r without a network mode it switches to at once.
func (r resize) restarts(m *engine.Machine) resize {
	if ok, _ := engine.LiveNetwork(m, r.Network); r.Network != "" && ok {
		return r.without("network")
	}
	return r
}

// without is r without its change of key ("network", ...: its what).
func (r resize) without(key string) resize {
	switch key {
	case "network":
		r.Network, r.notLive = "", ""
	case "cpus":
		r.CPUs = 0
	case "memory":
		r.MemMiB = 0
	case "disk":
		r.DiskGiB = 0
	case "nested":
		r.Nested = nil
	case "balloon":
		r.Balloon = nil
	}
	r.what = slices.DeleteFunc(slices.Clone(r.what), func(w string) bool { return strings.HasPrefix(w, key+" ") })
	return r
}

// String is the changes, e.g. "cpus 2 → 4, memory 4096 → 8192 MiB".
func (r resize) String() string { return strings.Join(r.what, ", ") }

// labels are the SettingLabels of the new values.
func (r resize) labels() map[string]string {
	l := map[string]string{}
	for k, v := range map[string]int{"cpus": r.CPUs, "memory": r.MemMiB, "disk": r.DiskGiB} {
		if v > 0 {
			l[engine.SettingLabel(k)] = strconv.Itoa(v)
		}
	}
	if r.Nested != nil {
		l[engine.SettingLabel("nested")] = strconv.FormatBool(*r.Nested)
	}
	if r.Balloon != nil {
		l[engine.SettingLabel("balloon")] = strconv.FormatBool(*r.Balloon)
	}
	if r.Network != "" {
		l[engine.SettingLabel("network")] = r.Network
	}
	return l
}

// apply resizes the stopped machine m (its backend's Resize).
func (r resize) apply(ctx context.Context, t *ui.Task, m *engine.Machine) error {
	t.Phase("resizing (%s)", r)
	s := engine.Sizes{CPUs: r.CPUs, MemMiB: r.MemMiB, DiskGiB: r.DiskGiB, Nested: r.Nested, Balloon: r.Balloon, Network: r.Network}
	return engine.BackendOf(m).Resize(ctx, t.Log(), m.Name, s, r.labels())
}

// failed is the replace reason of r that the backend refused with err,
// e.g. "disk 10 → 20 GiB could not be applied in place (…)".
func (r resize) failed(err error) string {
	return fmt.Sprintf("%s could not be applied in place (%v)", r, err)
}

// settleActions are what settle does to the machine and the user.
type settleActions struct {
	warn func(string)
	// resize applies a resize to the stopped machine (resize.apply).
	resize func(resize) error
	// confirm asks whether to replace it (confirmReplace).
	confirm     func(why []string) (bool, error)
	interactive bool // a terminal to ask in (ui.Interactive)
}

// settle decides what start does with p's machine m, why and rs its
// replaceReasons; true: replace it (replace: agreed already). A running
// one is used as it is, with a note. A stopped one takes new sizes as it
// is, without a question. If the backend refuses them (a refused resize
// changes nothing, labels neither, so the next start tries again), that
// is a reason to replace it as any other: with a terminal the replace
// question decides, without one it stays and boots with its old sizes,
// with a warning; as it does when it is kept, outdated, and the sizes
// still fail.
func settle(p *project.Project, m *engine.Machine, why []string, rs resize, replace bool, a settleActions) (bool, error) {
	switch {
	case m.Running() && len(why) > 0:
		// A running machine is used as it is: start never takes it away
		// from under whoever works in it.
		a.warn(outdated(p, changedKeys(why, rs)))
		return false, nil
	case m.Running():
		if rs.any() {
			a.warn(resized(p, rs))
		}
		return false, nil
	case len(why) == 0 && !rs.any():
		return false, nil
	}
	var failed string // the sizes the backend refused
	if len(why) == 0 {
		// Stopped: it takes the new sizes as it is, no question. Only a
		// vm machine has sizes (a container's settings have none,
		// another backend is a reason).
		err := a.resize(rs)
		if err == nil {
			return false, nil
		}
		if errors.Is(err, context.Canceled) {
			return false, err
		}
		failed, rs = rs.failed(err), resize{}
		why = []string{failed}
		if !replace && !a.interactive {
			a.warn(keptSizes(p, failed, false))
			return false, nil
		}
	}
	ok := replace
	if !ok {
		// Without the sizes: a kept machine takes them still.
		var err error
		if ok, err = a.confirm(why); err != nil {
			return false, err
		}
	}
	if ok {
		return true, nil
	}
	if rs.any() {
		// Kept as it is, outdated: the sizes it takes still.
		if err := a.resize(rs); errors.Is(err, context.Canceled) {
			return false, err
		} else if err != nil {
			failed = rs.failed(err)
		}
	}
	if failed != "" {
		// Without a terminal confirm asked nothing.
		a.warn(keptSizes(p, failed, a.interactive))
	}
	return false, nil
}

// keptSizes says that p's stopped machine boots with its old sizes, as
// failed (resize.failed), and how a new machine gets them; declined: the
// replace question was answered no, in a terminal.
func keptSizes(p *project.Project, failed string, declined bool) string {
	if declined {
		return fmt.Sprintf("%s keeps its old sizes: %s (a new machine applies them: answer yes at the next %s)", p.Name, failed, ui.Cyan("vmchamp start"))
	}
	return fmt.Sprintf("%s keeps its old sizes: %s · %s", p.Name, failed, recreateHint(p, false))
}

// recreateHint says which command replaces p's machine without asking,
// also without a terminal (start --recreate, after stop if it runs), and
// what of it stays.
func recreateHint(p *project.Project, running bool) string {
	stop, start := recreateCommands(p)
	if running {
		start = stop + " && " + start
	}
	stays := "the home stays"
	if p.Dir != "" {
		stays = "/work and the home stay"
	}
	return ui.Cyan(start) + " replaces it, " + stays
}

// sizeChange is "key old → new unit"; "key new unit" without an old one.
func sizeChange(key, old, new, unit string) string {
	if old == "" {
		return key + " " + new + unit
	}
	return key + " " + old + " → " + new + unit
}

// resized says that p's running machine is to get r: stop and start
// apply it.
func resized(p *project.Project, r resize) string {
	if r.notLive != "" {
		return fmt.Sprintf("%s: %s (%s: applies at the next start) · %s applies it", p.Name, r, r.notLive, ui.Cyan("vmchamp stop && vmchamp start"))
	}
	return fmt.Sprintf("%s: %s · %s applies it", p.Name, r, ui.Cyan("vmchamp stop && vmchamp start"))
}

// appliedWhen says when rs applies to p's machine m: at the next start,
// or, a running machine's network mode that changes in place
// (engine.LiveNetwork) and nothing else, by start at once.
func appliedWhen(m *engine.Machine, rs resize) string {
	if m != nil && m.Running() && rs.any() && !rs.restarts(m).any() {
		return "vmchamp start applies it at once"
	}
	if m != nil && m.Running() && rs.Network != "" {
		if _, why := engine.LiveNetwork(m, rs.Network); why != "" {
			return "applied at the next start: " + why
		}
	}
	return "applied at the next start"
}

// machineDiff is replaceReasons of p's machine m with s, and the
// features and base as they are now; madeByNewer's error for one of a
// newer vmchamp.
func machineDiff(p *project.Project, s *settings.Settings, m *engine.Machine) ([]string, resize, error) {
	if err := madeByNewer(p.Name, m); err != nil {
		// Not outdated: newer than this vmchamp, which keeps it as it is.
		return nil, resize{}, err
	}
	fs, _, _, _, err := projectFeatures(s)
	if err != nil {
		return nil, resize{}, err
	}
	why, rs := replaceReasons(m, s, p.User, machineHash(p, s, fs), "")
	return why, rs, nil
}

// changedKeys are why and the keys of rs as "… changed", for a machine
// that is replaced (which covers rs too).
func changedKeys(why []string, rs resize) []string {
	if !rs.any() {
		return why
	}
	var keys []string
	for _, w := range rs.what {
		k, _, _ := strings.Cut(w, " ")
		keys = append(keys, k)
	}
	return append(slices.Clip(why), strings.Join(keys, ", ")+" changed")
}

// appliesBy is the command that brings m to the settings, why and rs its
// replaceReasons: a running machine that differs must stop first (start
// never changes one under whoever works in it), unless it is only a
// network mode it switches to at once (engine.LiveNetwork); else start.
func appliesBy(m *engine.Machine, why []string, rs resize) string {
	if m != nil && m.Running() && (len(why) > 0 || rs.restarts(m).any()) {
		return "vmchamp stop && vmchamp start"
	}
	return "vmchamp start"
}

// outdated says that p's machine is outdated for why (replaceReasons), and
// what replaces it.
func outdated(p *project.Project, why []string) string {
	return fmt.Sprintf("%s is outdated (%s) · %s", p.Name, strings.Join(why, ", "), ui.Cyan("vmchamp stop && vmchamp start"))
}

// confirmReplace asks before a new VM replaces m, outdated for why: also
// with the home on the host, Docker's data (plan.DataVolume, on the VM's
// disk) and what was installed by hand go with it. Without a terminal to
// ask, m stays.
func confirmReplace(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, why []string) (bool, error) {
	if !ui.Interactive() {
		// m is stopped (settle), or runs without an ssh port (replaceNoSSH).
		t.Warn("%s is outdated (%s) · %s", p.Name, strings.Join(why, ", "), recreateHint(p, m.Running()))
		return false, nil
	}
	defer t.Ask()()
	q := fmt.Sprintf("%s is outdated (%s). Replace it? %s", p.Name, strings.Join(why, ", "), replaceLoss(p, m))
	return ui.Confirm(ctx, stdin, os.Stdout, q, false)
}

// replaceNoSSH decides about p's machine m, running (its ports are known
// only then): one without an ssh port is of no use, and a new machine of
// the same image gets one, no build needed. True: replace it, as confirm
// (confirmReplace) agreed; declined, it is an error.
func replaceNoSSH(p *project.Project, m *engine.Machine, confirm func(why []string) (bool, error)) (bool, error) {
	if m.HasSSH() {
		return false, nil
	}
	ok, err := confirm([]string{"it has no ssh port"})
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("%s has no ssh port", p.VM())
	}
	return true, nil
}

// replaceLoss says what a new machine for m loses: all but /work (a
// scratch machine has none) and the home, if it lives on the host.
func replaceLoss(p *project.Project, m *engine.Machine) string {
	var kept []string
	if p.Dir != "" {
		kept = append(kept, "/work")
	}
	if m.Labels[engine.SettingLabel("persist")] == "true" {
		kept = append(kept, p.VMHome())
	}
	lost := "Everything in it is lost"
	if len(kept) > 0 {
		lost = "Everything outside " + strings.Join(kept, " and ") + " is lost"
	}
	return lost + ", Docker's containers, images and volumes too"
}

// setup asks the settings of the project anew, proposing the saved ones.
func setup(ctx context.Context, args []string) error {
	p, _, err := load(ctx, newFlags("setup"), args)
	if err != nil {
		return err
	}
	if !ui.Interactive() {
		return errors.New("setup asks questions: run it in a terminal")
	}
	if err := checkPlace(ctx, p); err != nil {
		return err
	}
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	cur, err := settings.Load(path)
	if err != nil {
		ui.Warn(os.Stdout, "%v", err)
		cur = nil
	}
	if cur != nil {
		// The questions propose them fitted (settings.Proposal).
		fitted := *cur
		if notes := fitted.Fit(settings.DetectHost()); len(notes) > 0 {
			ui.Warn(os.Stdout, "the saved settings do not fit this host: %s", strings.Join(notes, ", "))
		}
	}
	s, err := runSetup(ctx, p, cur)
	if err != nil {
		return err
	}
	if b, err := engine.BackendNamed(s.Backend); err == nil {
		if pf, ok := b.(engine.Preflighter); ok {
			// Before it offers a start (and its build).
			if err := pf.Preflight(ctx); err != nil {
				return fmt.Errorf("settings saved, but %w", err)
			}
		}
	}
	// A rules file made before has not the new features' suggestions.
	for _, l := range featureRulesInfo(p, addedFeatures(cur, s)) {
		fmt.Println(l)
	}
	// Another engine than the machine is on: asked now, start would
	// not find it there.
	if ms, _, _ := installedMachines(ctx); otherEngineMachine(p, s, ms) != nil {
		path, err := p.SettingsFile()
		if err != nil {
			return err
		}
		moved, err := moveEngine(p, s, otherEngineMachine(p, s, ms), path, settingsWhere(p), engineMove{
			confirm: func(q string) (bool, error) { return ui.Confirm(ctx, stdin, os.Stdout, q, false) },
			remove:  func(m *engine.Machine) error { return removeMachine(ctx, p, m) },
			kind:    func(ep engine.Endpoint) string { return engine.EngineKind(ctx, ep) },
			out:     os.Stdout,
		})
		if err != nil {
			return err
		}
		if moved {
			// Asked above: start makes it anew on the new engine.
			return startArgs(ctx, args, true)
		}
	}
	noMachines := !engine.CanQEMU() && !engine.HasEngine()
	if !noMachines {
		// A running machine's new network mode, at once where it can.
		applied, err := setupNetworkNow(ctx, termOut(), p, s)
		if err != nil {
			return err
		}
		if applied && onlyNetwork(cur, s) {
			// Nothing left for a start to apply.
			fmt.Printf("%s  settings saved\n", ui.Bold(p.Name))
			return nil
		}
	}
	diff := func(m *engine.Machine) ([]string, resize) {
		why, rs, err := machineDiff(p, s, m)
		if err != nil {
			return nil, resize{} // start reports it
		}
		return why, rs
	}
	o, m, err := setupOffer(cur, s, noMachines, func() (*engine.Machine, error) { return ownVM(ctx, p, io.Discard) }, diff)
	if err != nil {
		return err
	}
	switch o {
	case offerRestart:
		_, rs := diff(m)
		q := fmt.Sprintf("%s runs. Restart it now for %s? What runs in it stops; its files all stay", p.Name, rs)
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, false)
		if err != nil {
			return err
		}
		if ok {
			if err := stop(ctx, args); err != nil {
				return err
			}
			return startArgs(ctx, args, false)
		}
	case offerRecreate:
		was, will := cur.Linux().Name, s.Linux().Name
		if cur.Backend != s.Backend {
			was, will = was+" on "+cur.Backend, will+" on "+s.Backend
		}
		if cur.NoSudo != s.NoSudo {
			sudo := func(no bool) string {
				if no {
					return " without sudo"
				}
				return " with sudo"
			}
			was, will = was+sudo(cur.NoSudo), will+sudo(s.NoSudo)
		}
		q := fmt.Sprintf("%s runs %s. Recreate it with %s now? %s", p.Name, was, will, replaceLoss(p, m))
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, false)
		if err != nil {
			return err
		}
		if ok {
			if err := stop(ctx, args); err != nil {
				return err
			}
			// Asked above: start does not ask again.
			return startArgs(ctx, args, true)
		}
	case offerStart:
		q := fmt.Sprintf("%s has no machine yet. Start it now?", p.Name)
		ok, err := ui.Confirm(ctx, stdin, os.Stdout, q, true)
		if err != nil {
			return err
		}
		if ok {
			return startArgs(ctx, args, false)
		}
	}
	var why []string
	var rs resize
	if m != nil {
		why, rs = diff(m)
	}
	fmt.Printf("%s  settings saved %s %s applies them\n", ui.Bold(p.Name), ui.Dim("·"), ui.Cyan(appliesBy(m, why, rs)))
	return nil
}

// setupNetworkNow gives p's running machine the network mode of the
// settings s at once, where it can (networkNow), and runs Setup in it,
// so that it says its new mode (vmchamp-info, the prompt); where it
// cannot, it says why: the next start applies it. A machine that does
// not run or keeps its mode: nothing. applied: it switched the mode now.
// What it says goes to o.
func setupNetworkNow(ctx context.Context, o netOut, p *project.Project, s *settings.Settings) (applied bool, err error) {
	m, err := ownVM(ctx, p, io.Discard)
	if err != nil || m == nil || !m.Running() {
		return false, nil // setupOffer and start report it
	}
	_, rs, err := machineDiff(p, s, m)
	if err != nil || rs.Network == "" {
		return false, nil
	}
	if ok, why := engine.LiveNetwork(m, rs.Network); !ok {
		if why != "" {
			fmt.Fprintf(o.w, "%s  %s: %s, applies at the next start\n", ui.Bold(p.Name), sizeChange("network", m.Labels[engine.SettingLabel("network")], rs.Network, ""), why)
		}
		return false, nil
	}
	err = liveChange(ctx, o, p, s, func(task *ui.Task, m *engine.Machine) (bool, error) {
		_, rs, err := machineDiff(p, s, m)
		if err != nil || rs.Network == "" {
			return false, err
		}
		if rs, err = networkNow(ctx, task, p, m, rs); err != nil {
			return false, err
		}
		// Not at once any more (resize.notLive): start says it.
		applied = rs.Network == ""
		return applied, nil
	})
	return applied, err
}

// onlyNetwork tells whether the settings s differ from cur in the
// network mode alone (what the host always gives, timezone and locale,
// aside): then a live switch left nothing for a start to apply.
func onlyNetwork(cur, s *settings.Settings) bool {
	if cur == nil || s == nil {
		return false
	}
	c := *cur
	c.Network, c.Timezone, c.Locale = s.Network, s.Timezone, s.Locale
	return c == *s
}

// liveChange runs change on p's running machine under its lock (a start
// or stop may have come first: then nothing), and if it changed the
// machine (true), Setup in it with the settings s, so that the machine
// says its network mode as it is now (vmchamp-info, the prompt).
// checkPlace first, as start: netd reads the rules (and the files beside
// them) again. Its task (netOut.task) says what it does: on the
// terminal, or quiet to o.w.
func liveChange(ctx context.Context, o netOut, p *project.Project, s *settings.Settings, change func(*ui.Task, *engine.Machine) (bool, error)) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	_, pub, err := runcfg.EnsureKey(home)
	if err != nil {
		return err
	}
	_, _, userFeatures, _, err := projectFeatures(s)
	if err != nil {
		return err
	}
	_, rootPub, err := rootKey()
	if err != nil {
		return err
	}
	// netd reads the rules again after the switch (also to filtered).
	if err := checkPlace(ctx, p); err != nil {
		return err
	}
	task := o.task(p.Name)
	defer task.Stop()
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := ownVM(ctx, p, task.Log())
	if err != nil || m == nil || !m.Running() {
		return err
	}
	if ok, err := change(task, m); err != nil || !ok {
		return err
	}
	task.Phase("setting up the machine")
	return setupMachine(ctx, task, p, s, m, pub, rootPub, userFeatures)
}

// offer is what setup offers once the settings are saved.
type offer int

const (
	offerNone     offer = iota
	offerStart          // start the machine: there is none yet
	offerRecreate       // recreate the running machine right away
	offerRestart        // restart the running machine: it only has new sizes
)

// setupOffer is what setup offers after saving s, cur the settings
// before (nil: none), with the project's machine on either backend that
// find returns (nil: none), and that machine: without one to start it,
// as start does, a scratch machine too; a running one whose Linux or
// backend changed to recreate it, as start never replaces a running
// machine; a running one that only has new sizes (diff, replaceReasons)
// to restart it, which resizes it; else nothing, start applies the
// rest. On a host that can run
// no machines (noMachines) it does not look and offers nothing. If find
// fails, that is the error only with the Linux or backend changed (the
// recreate question); else it offers nothing, and start reports it.
func setupOffer(cur, s *settings.Settings, noMachines bool, find func() (*engine.Machine, error), diff func(*engine.Machine) ([]string, resize)) (offer, *engine.Machine, error) {
	if noMachines {
		return offerNone, nil, nil
	}
	changed := cur != nil && (cur.Linux() != s.Linux() || cur.Backend != s.Backend || cur.NoSudo != s.NoSudo)
	m, err := find()
	switch {
	case err != nil && changed:
		return offerNone, nil, err
	case err != nil:
		return offerNone, nil, nil
	case m == nil:
		return offerStart, nil, nil
	case m.Running() && changed:
		return offerRecreate, m, nil
	case m.Running():
		if why, rs := diff(m); len(why) == 0 && rs.any() {
			return offerRestart, m, nil
		}
	}
	return offerNone, m, nil
}

// ensureSettings returns the project's settings, running the setup dialog
// first if there are none yet; without a terminal to ask, that fails.
func ensureSettings(ctx context.Context, p *project.Project) (*settings.Settings, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return nil, err
	}
	if s != nil {
		h := settings.DetectHost()
		if notes := s.Fit(h); len(notes) > 0 {
			ui.Warn(os.Stderr, "%s", outOfRange(p, notes))
		}
		s.TakeHost(h)
		return s, nil
	}
	if !ui.Interactive() {
		// As setup: what the machine is (backend, network, ...) is the
		// user's to choose, not a default's.
		return nil, noSettingsError(p)
	}
	return runSetup(ctx, p, nil)
}

// noSettingsError is start's (and scratch's) refusal without a terminal
// when p has no settings yet: what to run in one first.
func noSettingsError(p *project.Project) error {
	return fmt.Errorf("%s has no settings yet and there is no terminal to ask them; in a terminal: %s", p.Name, setupCommand(p))
}

// outOfRange says that p's saved sizes are out of range on this host, as
// notes (settings.Fit) says, and that start uses them fitted.
func outOfRange(p *project.Project, notes []string) string {
	return fmt.Sprintf("%s's settings do not fit this host, start uses %s · %s saves them so", p.Name, strings.Join(notes, ", "), ui.Cyan("vmchamp setup"))
}

// runSetup asks the settings, proposing cur (nil: the defaults for this
// host), and saves them; the machine's name too, which sets p.Name, as
// long as p has no machine (a scratch machine: no settings either); then
// the name stays, rm resets it. It needs a terminal (ui.Interactive).
func runSetup(ctx context.Context, p *project.Project, cur *settings.Settings) (*settings.Settings, error) {
	h := settings.DetectHost()
	h.Git = isGitRepo(p.Dir)
	propose := settings.Defaults(h)
	if cur != nil {
		propose = *cur
	} else if p.Dir == "" {
		// A scratch machine is thrown away soon: the smallest size (small, if it fits).
		small := settings.Presets(h)[0]
		propose.CPUs, propose.MemMiB = small.CPUs, small.MemMiB
	}
	s := propose
	ms, err, cerr := installedMachines(ctx)
	if err != nil {
		return nil, err
	}
	if cerr == nil {
		// The engine answered (if there is one): what it is, for what
		// does not fit a container machine there and the sudo help.
		h.SetEngineCaps(ctx)
	}
	if h.Engine {
		// The engine row: those that answer here, the recorded one
		// proposed, else the one the machine is on or the run's.
		h.Engines = engine.EngineChoices(ctx)
		if !propose.OnEngine() || propose.EngineHost == "" {
			propose.Engine, propose.EngineHost, _ = proposeEngine(p, ms, h.Engines)
		}
	}
	fixed := nameFixed(p, cur != nil, ms)
	name, taken := p.Name, nameTaken(p, ms)
	if !fixed {
		name = freeName(p.Name, taken)
	}
	if ui.Live() {
		// The form redraws its lines: stdout must be a terminal too.
		s = settings.Proposal(propose, h)
		if name, err = setupForm(ctx, &s, h, name, fixed, taken, cur != nil); err != nil {
			return nil, err
		}
		p.Name = name
	} else {
		// As status: the name and what it is, then the details.
		fixedName := func() {
			ui.KV(os.Stdout, "name", "%s %s", name, ui.Dim("("+fixedNote+")"))
		}
		// Settings saved: setup was asked for to change them, so ask
		// right away. The first time: the proposal, which Enter takes whole.
		edit := cur != nil
		if edit {
			fmt.Printf("%s  settings %s\n\n", ui.Bold(name), ui.Dim("(Enter keeps, ? explains)"))
			if fixed {
				fixedName()
			}
		} else {
			s = settings.Proposal(propose, h)
			fmt.Printf("%s  proposed settings\n\n", ui.Bold(name))
			if fixed {
				fixedName()
			} else {
				ui.KV(os.Stdout, "name", "%s", name)
			}
			showSettings(os.Stdout, &s, p, true, netd.Network{})
			ok, err := ui.Confirm(ctx, stdin, os.Stdout, "use these settings?", true)
			if err != nil {
				return nil, err
			}
			edit = !ok
		}
		if edit && !fixed {
			if name, err = askName(ctx, name, taken); err != nil {
				return nil, err
			}
		}
		p.Name = name
		if edit {
			if s, err = settings.Ask(ctx, stdin, os.Stdout, propose, h); err != nil {
				return nil, err
			}
		}
	}
	s.Name = p.Name
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	where := settingsWhere(p)
	// A container's engine is the row's (setup asks to move a machine
	// on another one); none answers: recordEngine below, or start.
	if !s.OnEngine() {
		s.Engine, s.EngineHost = "", ""
	}
	if !h.Git {
		s.Clone = false // the form locks it
	}
	if err := s.SaveMisfit(h); err != nil {
		return nil, err // the form and the questions refuse it already
	}
	if err := s.Save(path, where); err != nil {
		return nil, err
	}
	if err := recordEngine(ctx, p, &s, path, where); err != nil {
		return nil, err
	}
	return &s, nil
}

// settingsWhere names p in its settings file's comment (settings.Format).
func settingsWhere(p *project.Project) string {
	if p.Dir == "" {
		return "the scratch machine " + p.Name
	}
	return p.Dir
}

// nameFixed tells whether setup keeps p's name: if p has a machine (of
// ms), and a scratch machine once it has settings (saved): its files are
// named after it, a new name would have to move them. A project's are
// not: without a machine its name may change, also to get out of a name
// another project took.
func nameFixed(p *project.Project, saved bool, ms []engine.Machine) bool {
	return saved && p.Dir == "" || slices.ContainsFunc(ms, func(m engine.Machine) bool { return m.Name == p.VM() && takenBy(p, &m) == "" })
}

// fixedNote says by the name, in setup, why it cannot be changed.
const fixedNote = "fixed while there is a machine: vmchamp rm first to rename it"

// nameTaken returns who of another project has the machine (of ms) that
// p would have with a name, or saved settings with that name (setup
// without a start yet), "" if none.
func nameTaken(p *project.Project, ms []engine.Machine) func(name string) string {
	saved := savedNames()
	return func(name string) string {
		q := *p
		q.Name = name
		i := slices.IndexFunc(ms, func(m engine.Machine) bool { return m.Name == q.VM() })
		if i < 0 {
			return savedBy(&q, saved)
		}
		if p.Dir == "" {
			// p has no machine (runSetup): a scratch one of that name is another.
			return owner(&ms[i])
		}
		return takenBy(&q, &ms[i])
	}
}

// savedName is the machine name a settings file (path) saves, and whose
// it is: the project directory, or scratch.
type savedName struct{ path, name, owner string }

// savedNames are the names of all saved settings (project.SettingsDir).
func savedNames() []savedName {
	dir, err := project.SettingsDir()
	if err != nil {
		return nil
	}
	confs, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	var ns []savedName
	for _, c := range confs {
		// Only the name: settings that do not load (a backend not
		// here, say) still hold it.
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		n := savedName{path: c, owner: settingsOwner(c)}
		for l := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "name="); ok {
				n.name = v
			}
		}
		if n.name == "" {
			// As project.Find names it: after the directory, the key's start.
			key := strings.TrimSuffix(filepath.Base(c), ".conf")
			n.name = key[:max(strings.LastIndexByte(key, '-'), 0)]
		}
		ns = append(ns, n)
	}
	return ns
}

// savedBy says whose saved settings, not p's own, name p.Name: their
// project directory, or scratch; "" if none.
func savedBy(p *project.Project, saved []savedName) string {
	own, _ := p.SettingsFile()
	for _, n := range saved {
		if n.name == p.Name && n.path != own {
			return n.owner
		}
	}
	return ""
}

// settingsOwner is the project directory a settings file names in its
// first line (settings.Format), "scratch" for a scratch machine's.
func settingsOwner(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "another project"
	}
	defer f.Close()
	line, _ := bufio.NewReader(io.LimitReader(f, 4096)).ReadString('\n')
	dir, ok := strings.CutPrefix(line, "# vmchamp setup for ")
	if dir, _, found := strings.Cut(dir, "; change it with"); ok && found {
		if strings.HasPrefix(dir, "the scratch machine ") {
			return "scratch"
		}
		return dir
	}
	return "another project"
}

// freeName is name, or if that is taken, name-2, -3, ...
func freeName(name string, taken func(string) string) string {
	def := name
	for i := 2; taken(def) != ""; i++ {
		suffix := fmt.Sprintf("-%d", i)
		def = strings.TrimRight(name[:min(len(name), 32-len(suffix))], "-") + suffix
	}
	return def
}

const nameHelp = "the machine's name and ssh host: lowercase letters, digits, - and _, at most 32"

// askName asks the machine's name, proposing def, until it gets one that
// is not taken.
func askName(ctx context.Context, def string, taken func(string) string) (string, error) {
	for {
		a, err := ui.Field(ctx, stdin, os.Stdout, "name", def, nameHelp)
		if err != nil {
			return "", err
		}
		if err := checkName(a, taken); err != nil {
			ui.Invalid(os.Stdout, err.Error(), nameHelp)
		} else {
			return a, nil
		}
	}
}

// checkName says why a will not do as the machine's name, nil if it will.
func checkName(a string, taken func(string) string) error {
	if !project.ValidName(a) {
		return fmt.Errorf("%q is not a name", a)
	}
	if who := taken(a); who != "" {
		return fmt.Errorf("%s is taken by %s, pick another name", a, who)
	}
	return nil
}

// setupForm is the setup dialog on a terminal: the name (unless fixed,
// see runSetup) and s's settings (settings.Rows) as one ui.Form, s
// already the proposal. It returns the name; edit: s were saved before.
func setupForm(ctx context.Context, s *settings.Settings, h settings.Host, name string, fixed bool, taken func(string) string, edit bool) (string, error) {
	title := "proposed settings"
	if edit {
		title = "settings"
	}
	fmt.Printf("%s\n\n", ui.Bold(title))
	row := ui.Row{Label: "name", Value: func() string { return name }, Help: nameHelp}
	if fixed {
		row.Note = func() string { return fixedNote }
		row.Help = "the name stays while there is a machine of it (a scratch machine: settings): vmchamp rm first to rename it"
	} else {
		row.Set = func(a string) error {
			if err := checkName(a, taken); err != nil {
				return err
			}
			name = a
			return nil
		}
	}
	err := ui.Form(ctx, stdin, os.Stdout, append([]ui.Row{row}, settings.Rows(s, h)...))
	return name, err
}

// showSettings prints s as KV lines on w (settingsLines), all of them.
// gnet: the machine's netd network (engine.Machine.Net), shown unless
// it is netd.Default or zero. p, if not nil, is the project, for the
// state of its network rules.
func showSettings(w io.Writer, s *settings.Settings, p *project.Project, all bool, gnet netd.Network) {
	var kv ui.KVList
	for _, l := range settingsLines(s, p, all, gnet) {
		kv.Add(l.key, "%s", l.value)
	}
	kv.Write(w)
}

// kvPair is a line of a KV block: key and value.
type kvPair struct{ key, value string }

// settingsLines are the settings s as KV lines, in the order setup asks
// them; all: also those without a value ("-") or off. gnet and p as for
// showSettings.
func settingsLines(s *settings.Settings, p *project.Project, all bool, gnet netd.Network) []kvPair {
	var ls []kvPair
	kv := func(k, v string) { ls = append(ls, kvPair{k, v}) }
	onOff := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	if c := engine.CapsOf(s.Backend); c.Aside != "" {
		kv("backend", s.Backend+ui.Aside("a "+c.Noun+", "+c.Aside))
	} else {
		kv("backend", s.Backend)
	}
	if s.OnEngine() && s.EngineHost != "" {
		kv("engine", cmp.Or(s.Engine, "engine")+ui.Aside(s.EngineHost))
	}
	kv("linux", s.Linux().Title)
	sz := s.Sizes()
	if sz.Has(engine.SizeCPUs) {
		kv("cpus", strconv.Itoa(s.CPUs))
	}
	if sz.Has(engine.SizeMemory) {
		kv("memory", settings.FormatMem(s.MemMiB))
	}
	if sz.Has(engine.SizeDisk) {
		kv("disk", fmt.Sprintf("%d GiB", s.DiskGiB))
	}
	if s.GitName != "" {
		kv("git", fmt.Sprintf("%s <%s>", s.GitName, s.GitEmail))
	} else if all {
		kv("git", ui.Dim("-"))
	}
	kv("ssh agent", onOff(s.SSHAgent))
	kv("clipboard", s.Clipboard.String())
	if s.NoSudo {
		kv("sudo", onOff(false)+ui.Aside("root only from the host: ")+ui.Cyan("ssh "+cmp.Or(s.Name, "NAME")+".root"))
	} else {
		kv("sudo", onOff(true))
	}
	if sz.Has(engine.SizeNested) {
		kv("nested", onOff(s.Nested))
	}
	if sz.Has(engine.SizeBalloon) {
		kv("balloon", onOff(s.Balloon))
	}
	network := ui.Mode(s.Network, ui.Color())
	if gnet.Valid() && gnet != netd.Default {
		// Another than usual: the host is on netd.Default's subnet.
		what := "subnet " + gnet.String()
		if s.Network == engine.NetAll || s.Network == engine.NetFiltered {
			what += ", the host's localhost at " + gnet.HostAlias().String()
		}
		network += ui.Aside(what)
	}
	switch s.Network {
	case engine.NetFiltered:
		hint := rulesHint(p)
		if what, cmd, ok := strings.Cut(hint, ": "); ok && ui.IsCommand(cmd) {
			hint = ui.Dim(what+": ") + ui.Cyan(cmd)
		} else {
			hint = ui.Dim(hint)
		}
		network += " " + ui.Dim("·") + " " + hint
	case engine.NetClosed:
		network += ui.Aside("nothing gets out")
	}
	kv("network", network)
	if s.Clone {
		kv("clone", onOff(true)+" "+ui.Dim("·")+" "+ui.Cyan("vmchamp pull"))
	} else if all {
		kv("clone", onOff(false))
	}
	if s.Features != "" || all {
		kv("features", featuresText(s))
	}
	return ls
}

// statusFlags returns the flag set of status and its --verbose and
// --ssh-config.
func statusFlags() (fl *flag.FlagSet, verbose, sshConf *bool) {
	fl = newFlags("status")
	sshConf = fl.Bool("ssh-config", false, "only print the ssh config entry of the running machine")
	verbose = fl.Bool("verbose", false, "also the settings without a value and a files section: where the\nproject's files are")
	return fl, verbose, sshConf
}

// Bounds of status's parts that run in the background (goAt): one that
// takes longer is left out.
const (
	usageTimeout = 3 * time.Second  // a running machine's CPU and memory (Stats)
	quickTimeout = 2 * time.Second  // netd's timed switch, the rules' state, .git's news
	hostTimeout  = 5 * time.Second  // check.ForProject
	probeTimeout = 12 * time.Second // the isolation probe in the machine (statusTimeout each)
)

// statusSections is what status asks of the host: only what touches the
// project's machine. A var for tests; vmchamp self status runs all of
// check.Sections.
var statusSections = []func(*check.Env) check.Section{check.ForProject}

// status shows the project's machine, its settings and what runs for it,
// one fact a line (with --verbose also those of none, as "-"), then what
// is wrong with it or with the host for it (check.ForProject), as
// "warning:" or "error:" with a hint below. Its slow parts run at once,
// each with a timeout. It changes nothing, and exits 1 if something
// fails that vmchamp cannot work with.
func status(ctx context.Context, args []string) error {
	fl, verbose, sshConf := statusFlags()
	p, home, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	if *sshConf {
		return sshConfig(ctx, p, home)
	}
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(path)
	if err != nil {
		return err
	}
	// One spinner over all of it and the report in one piece at the end,
	// not a spinner in the middle of it. The defer stops it on an error.
	var sp *ui.Spinner
	if ui.Live() {
		sp = ui.NewSpinner(os.Stdout)
		defer sp.Stop()
		sp.Set("reading the machine")
	}
	// Independent of the machine: .git's news.
	var git *pending[string]
	if s != nil && p.Dir != "" && !s.Clone {
		// As start says it, without saving the record (status writes nothing).
		git = goAt(quickTimeout, func() string { msg, _, _ := gitNews(ctx, p); return msg })
	}
	_, _, m, err := statusMachine(ctx, p, s)
	// The engine the container machine is on does not answer: the
	// project and its settings all the same, the machine as unknown.
	downEP, engineDown := engine.DownEndpoint(err)
	if err != nil && !engineDown {
		return err
	}
	running := m != nil && m.Running()

	// What needs the machine, all at once.
	e := &check.Env{Ctx: ctx, Home: home, Project: p, Machine: m, Verbose: *verbose}
	if s != nil {
		e.Backend = s.Backend
	}
	if m != nil {
		e.Backend = m.Backend
	}
	host := goAt(hostTimeout, func() []check.Section { return runSections(e, statusSections, hostTimeout) })
	var usage *pending[string]
	var timed *pending[string]
	if running {
		usage = goAt(usageTimeout, func() string { return usageText(ctx, m) })
		timed = goAt(quickTimeout, func() string {
			// A timed switch (vmchamp network --for), as netd has it.
			if st, ok := netdState(ctx, m); ok && st.Timed() {
				return timedText(st, time.Now(), ui.Color()) + " " + ui.Dim("· vmchamp network "+st.After+" ends it")
			}
			return ""
		})
	}
	type netReport struct {
		line  string
		items []check.Item
	}
	var netRes *pending[netReport]
	netTitle := ""
	if m != nil && (running && m.Isolated() || m.Filtered()) {
		target := ""
		if otherProject(p) != "" {
			target = " " + projectArgs(p)[0]
		}
		if m.Filtered() {
			netTitle = "rules"
			netRes = goAt(quickTimeout, func() netReport {
				rr := readRules(p)
				rr.netd = netdFilesOf(ctx, m)
				line, items := rulesStatus(rr, target)
				return netReport{line, items}
			})
		} else {
			netTitle = "isolation"
			netRes = goAt(probeTimeout, func() netReport {
				line, items := isolationStatus(probeIsolation(ctx, p, m), target)
				return netReport{line, items}
			})
		}
	}

	var ref string
	var why []string
	var rs resize
	var unfit []string // settings.Fit's notes
	var lines []kvPair
	if s != nil {
		h := settings.DetectHost()
		unfit = s.Fit(h) // as start takes them
		s.TakeHost(h)
		ref = baseRef(p, s)
		if m != nil {
			if w, r, err := machineDiff(p, s, m); err == nil {
				why, rs = w, r
			}
		}
		gnet := netd.Network{}
		if m != nil && m.Labels[engine.SettingLabel("network")] == s.Network {
			gnet = m.Net
		}
		lines = settingsLines(s, p, *verbose, gnet)
	}
	setting := func(key string) string {
		for _, l := range lines {
			if l.key == key {
				return l.value
			}
		}
		return ""
	}
	target := ""
	if otherProject(p) != "" {
		target = " " + projectArgs(p)[0]
	}

	// The header: name, state, and what the machine is.
	var state string
	var stateHint check.Item
	switch {
	case engineDown:
		state = ui.Yellow("unknown") + ui.Aside("engine "+downEP.Host+" does not answer")
	case s == nil && m == nil:
		state = ui.Dim("no settings")
		stateHint = check.Item{Label: "no settings yet", Hint: "vmchamp setup" + target}
	case m == nil:
		state = ui.Dim("no machine")
		stateHint = check.Item{Label: "no machine yet", Hint: "vmchamp start" + target}
	case running:
		state = ui.Green("running")
	default:
		state = ui.Yellow(m.State)
		stateHint = check.Item{Label: "the machine is " + m.State, Hint: "vmchamp start" + target}
	}
	var about []string
	switch {
	case m != nil:
		about = append(about, m.Backend)
	case s != nil:
		about = append(about, s.Backend)
	}
	if s != nil {
		title, _, _ := strings.Cut(s.Linux().Title, " (")
		about = append(about, title)
	}
	built := ""
	var rec engine.Base
	if m != nil {
		built = m.Labels[builtLabel]
		_, rec, _ = machineBase(m, ref)
	} else if _, b, ok := engine.NewestBase(ref); ref != "" && ok {
		built, rec = b.Built, b
	}
	image, note := "", ""
	if built != "" {
		by := ""
		if m != nil {
			by = m.Labels[builtByLabel]
		}
		var age string
		age, image, note = imageAge(built, by, rec, time.Now(), newerBaseText(m, time.Now()))
		about = append(about, "image "+age)
		image += fromText(rec, *verbose)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "%s  %s%s\n", ui.Bold(p.Name), state, ui.Aside(strings.Join(about, " · ")))

	// The essentials; with --verbose also the lines without a value ("-").
	var kvs ui.KVList
	kv := func(key, v string) {
		if v == "" && !*verbose {
			return
		}
		if v == "" {
			v = ui.Dim("-")
		}
		kvs.Add(key, "%s", v)
	}
	if s != nil {
		if c := engine.CapsOf(s.Backend); len(c.Sizes) == 0 {
			// It takes what the host has.
			kv("machine", c.Noun+ui.Aside(c.Aside))
		} else {
			what := fmt.Sprintf("%d %s · %s", s.CPUs, plural(s.CPUs, "cpu"), settings.FormatMem(s.MemMiB))
			if used, size, ok := vmDiskUse(p.VM()); m != nil && m.Caps().HostDisk && ok {
				what += " · disk " + diskText(used, size, " of ")
			} else {
				what += fmt.Sprintf(" · disk %d GiB", s.DiskGiB)
			}
			kv("machine", what)
		}
		kv("network", setting("network"))
	}
	if timed != nil {
		if line, _ := timed.wait(); line != "" {
			kv("timed", line)
		}
	}
	var netItems []check.Item
	if netRes != nil {
		r, ok := netRes.wait()
		if !ok {
			r.line = ui.Dim("not checked · no answer in time")
		}
		netItems = r.items
		kv(netTitle, r.line)
	}
	// The command to copy: the Include (start) makes the name an ssh host.
	login := ""
	if m != nil && m.HasSSH() {
		login = ui.Cyan(fmt.Sprintf("ssh %s@%s", userOf(p, m), p.Name))
	}
	kv("ssh", login)
	fwds := ""
	if running {
		fwds = forwardsText(p)
	}
	kv("forwards", fwds)
	u := ""
	if usage != nil {
		u, _ = usage.wait()
	}
	kv("usage", u)
	if s != nil {
		kv("features", setting("features"))
		for _, l := range lines {
			switch {
			case slices.Contains([]string{"backend", "linux", "cpus", "memory", "disk", "network", "features"}, l.key):
				// In the header and the lines above.
			case *verbose, l.key == "sudo" && s.NoSudo, l.key == "clone" && s.Clone:
				kv(l.key, l.value)
			}
		}
	}
	if m != nil {
		// A container's (only those have the labels).
		for _, l := range containerStatusLines(m) {
			kv(l.key, l.value)
		}
	}
	if note != "" || *verbose {
		kv("image", image)
	}
	if kvs.Len() > 0 {
		fmt.Fprintln(&out)
		kvs.Write(&out)
	}
	if m != nil && *verbose {
		vmStatusLines(&out, m)
	}
	if *verbose {
		statusPaths(ctx, &out, p, s, m, ref)
	}

	var sections []check.Section
	if len(unfit) > 0 {
		sections = append(sections, check.Section{Title: "settings", Items: []check.Item{{
			Status: check.Warn, Label: "sizes", Detail: "do not fit this host, start uses " + strings.Join(unfit, ", "),
			Hint: "vmchamp setup · saves them so",
		}}})
	}
	var newer *newerError
	switch {
	case errors.As(madeByNewer(p.Name, m), &newer):
		// Neither outdated nor resized: this vmchamp keeps it as it is.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Fail, Label: p.Name, Detail: newer.detail(), Hint: newer.hint(),
		}}})
	case len(why) > 0:
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Warn, Label: p.Name, Detail: "outdated (" + strings.Join(changedKeys(why, rs), ", ") + ")",
			Hint: appliesBy(m, why, rs),
		}}})
	case rs.any():
		// No new machine: the next start resizes it. A warning, as an Info
		// shows only verbose.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Warn, Label: p.Name, Detail: rs.String() + " (" + appliedWhen(m, rs) + ")", Hint: appliesBy(m, why, rs),
		}}})
	}
	if len(netItems) > 0 {
		sections = append(sections, check.Section{Title: netTitle, Items: netItems})
	}
	if git != nil {
		if msg, _ := git.wait(); msg != "" {
			sections = append(sections, check.Section{Title: "git", Items: []check.Item{{
				Status: check.Warn, Label: ".git", Detail: msg, Hint: gitNewsHint(p),
			}}})
		}
	}
	if s != nil {
		if hit := dockerNetOverlap(s.FeatureNames(), netd.HostNetworks()); len(hit) > 0 {
			sections = append(sections, check.Section{Title: "features", Items: []check.Item{{
				Status: check.Warn, Label: "docker", Detail: dockerNetDetail(hit), Hint: dockerNetHint,
			}}})
		}
	}
	if hs, ok := host.wait(); ok {
		sections = append(sections, hs...)
	} else if engineDown {
		// The host's checks (which say it too) took too long: the
		// error all the same.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Fail, Label: "engine", Detail: engine.Describe(downEP) + " does not answer (" + engine.DownReason(err) + ")",
			Hint: engine.StartHint(downEP),
		}}})
	}
	if stateHint.Label != "" {
		stateHint.Show = true
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{stateHint}})
	}
	if sp != nil {
		sp.Stop()
	}
	os.Stdout.Write(out.Bytes())
	if fails, _ := check.Render(os.Stdout, sections, *verbose); fails > 0 {
		os.Exit(1)
	}
	return nil
}

// usageText is status's usage line of the running machine m: its CPU
// and memory, "" if the backend does not say.
func usageText(ctx context.Context, m *engine.Machine) string {
	u, ok := engine.BackendOf(m).Stats(ctx, []string{m.Name})[m.Name]
	if !ok {
		return ""
	}
	if g := u.Guest; g != nil {
		// A vm's: qemu's memory on the host, of it what the guest uses
		// and its cache.
		return cpuText(u) + " cpu · " + memText(m, u, fmt.Sprintf(" on the host (guest %s + %s cache) of ", ui.Bytes(g.UsedBytes), ui.Bytes(g.CacheBytes))) + " memory"
	}
	return cpuText(u) + " cpu · " + memText(m, u, " of ") + " memory"
}

// imageAge is how old the base is at now (built, RFC 3339; ui.AgoAt):
// age for status's header, line for its image line, with the vmchamp
// that made the machine (by, builtByLabel; "" none said) and note. note
// is, from two days before start offers a rebuild (baseMaxAge,
// staleSince with rec), that threshold; or newer (newerBaseText), that a
// newer base is ready, in its place: start asks about that one. A
// machine with features is of their layer on the base, which has no age
// of its own: rebuilt with it.
func imageAge(built, by string, rec engine.Base, now time.Time, newer string) (age, line, note string) {
	t, err := time.Parse(time.RFC3339, built)
	if by != "" {
		by = " · made by vmchamp " + by
	}
	if err != nil {
		return "of unknown age", "built at an unknown time" + by, ""
	}
	d := now.Sub(t)
	age = ui.AgoAt(t, now)
	days := int(baseMaxAge.Hours() / 24)
	switch {
	case newer != "":
		note = newer
	case d > baseMaxAge:
		rec.Built = built
		if _, due := staleSince(rec, now); due {
			note = ui.Aside(fmt.Sprintf("over %d days, start offers a rebuild", days))
		} else {
			note = " " + ui.Dim(fmt.Sprintf("· over %d days ·", days)) + " " + ui.Cyan("vmchamp self rebuild")
		}
	case d > baseMaxAge-48*time.Hour:
		note = ui.Aside(fmt.Sprintf("start offers a rebuild at %d days", days))
	}
	return age, "built " + age + by + note, note
}

// statusMachine is p's machine as status shows it (nil: none), of the
// machines installed (ms, and msErr of the engine's); s are p's
// settings (nil: none yet). It only looks.
func statusMachine(ctx context.Context, p *project.Project, s *settings.Settings) (ms []engine.Machine, msErr error, m *engine.Machine, err error) {
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	defer cancel()
	ms, msErr, cErr := installedMachines(mctx)
	if msErr != nil {
		return nil, nil, nil, msErr
	}
	if cErr != nil && s != nil && s.OnEngine() {
		return nil, nil, nil, cErr
	}
	// The one on the settings' backend, if both have one of the name.
	if i := slices.IndexFunc(ms, func(m engine.Machine) bool {
		return m.Name == p.VM() && (s == nil || m.Backend == s.Backend)
	}); i >= 0 {
		m = &ms[i]
	} else if i := slices.IndexFunc(ms, func(m engine.Machine) bool { return m.Name == p.VM() }); i >= 0 {
		m = &ms[i]
	}
	if m, err = own(p, m); err != nil {
		return nil, nil, nil, err
	}
	return ms, msErr, m, nil
}

// lsFlags returns the flag set of ls and its --scratch.
func lsFlags() (fl *flag.FlagSet, scratch *bool) {
	fl = newFlags("ls")
	scratch = fl.Bool("scratch", false, "only the scratch machines")
	return fl, scratch
}

// machineNameList are the names of the machines of all projects and
// the scratch ones (only those: scratch), sorted, as ls lists them;
// none if they cannot be listed.
func machineNameList(ctx context.Context, scratch bool) []string {
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return nil
	}
	var names []string
	for _, m := range ms {
		if project.NameOf(m.Name) == m.Name || scratch && m.Labels[engine.ScratchLabel] != "true" {
			continue
		}
		names = append(names, project.NameOf(m.Name))
	}
	slices.Sort(names)
	return names
}

// ls lists the machines of all projects and the scratch ones: name (the
// ssh host), state and project directory. It changes nothing.
func ls(ctx context.Context, args []string) error {
	fl, scratch := lsFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	// The engines are asked at once (engine.DockerMachines), the run's
	// own at most machinesTimeout.
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, err, cErr := installedMachines(mctx)
	cancel()
	if err != nil {
		return err
	}
	// Problems come last, after the table.
	defer func() {
		switch {
		case cErr == nil:
		case errors.Is(cErr, engine.ErrDefaultEngineDown):
			// Only if a machine may be a container: else the builds' fallback
			// to the builder VM is no news (status tells).
			if dir, err := project.SettingsDir(); err == nil && anyDockerSettings(dir) {
				ui.Warn(os.Stdout, "the host's engine does not answer (%s): its containers are not listed", engine.DownReason(cErr))
			}
		default:
			ui.Warn(os.Stdout, "the containers are missing: %v", cErr)
		}
	}()
	// What is not a project's machine is no one's.
	ms = slices.DeleteFunc(ms, func(m engine.Machine) bool {
		return project.NameOf(m.Name) == m.Name ||
			*scratch && m.Labels[engine.ScratchLabel] != "true"
	})
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	if len(ms) == 0 {
		fmt.Printf("no machines %s %s creates one\n", ui.Dim("·"), ui.Cyan("vmchamp start"))
		return nil
	}
	// Stats samples for a quarter of a second.
	// By backend and engine: one machine's of each says which.
	running := map[string][]string{}
	backends := map[string]engine.Backend{}
	for _, m := range ms {
		if m.Running() {
			k := m.Backend + " " + m.Engine.Host
			running[k] = append(running[k], m.Name)
			backends[k] = engine.BackendOf(&m)
		}
	}
	us := map[string]engine.Usage{}
	for k, names := range running {
		maps.Copy(us, backends[k].Stats(ctx, names))
	}
	cpus, mems := map[string]string{}, map[string]string{}
	anyUsage := false
	for _, m := range ms {
		if u, ok := us[m.Name]; ok {
			cpus[m.Name], mems[m.Name] = cpuText(u), memText(&m, u, "/")
			anyUsage = true
		}
	}
	var rows [][]string
	home := homeDir()
	for _, m := range ms {
		state := m.State
		if m.Running() {
			state = ui.Green(state)
		}
		row := []string{ui.Bold(project.NameOf(m.Name)), state}
		if anyUsage {
			row = append(row, cpus[m.Name], mems[m.Name])
		}
		rows = append(rows, append(row, ui.Dim(lsWhere(&m, home))))
	}
	head := []string{"name", "state"}
	var right []int
	if anyUsage {
		head, right = append(head, "cpu", "memory"), []int{2}
	}
	ui.Table(os.Stdout, append(head, "where"), rows, right...)
	return nil
}

// lsWhere is ls's where of m: its project's directory (~ for home),
// whose it is and what kind.
func lsWhere(m *engine.Machine, home string) string {
	who := tildeHome(owner(m), home)
	if d := m.Labels[engine.ProjectLabel]; d != "" && project.NotOurs(d) {
		who += " · another user's"
	}
	if n := m.Caps().Noun; n != "" {
		who += " · " + n
	}
	if m.Caps().HostDisk {
		who += vmDiskNote(m.Name)
	}
	return who
}

// cpuText is the CPU of u as ls and status show it: "34%".
func cpuText(u engine.Usage) string { return fmt.Sprintf("%.0f%%", u.CPUPercent) }

// memText is the memory u of m uses, and of how much after sep: "2.1
// GiB / 4.0 GiB": the limit the engine has now (a container's, which
// follows the host at each start), else the one it was made with
// (vmchamp.memory); only the first without either.
func memText(m *engine.Machine, u engine.Usage, sep string) string {
	used := ui.Bytes(u.UsedBytes)
	if u.LimitBytes > 0 {
		return used + sep + ui.Bytes(u.LimitBytes)
	}
	if limit, err := strconv.Atoi(m.Labels[engine.SettingLabel("memory")]); err == nil && limit > 0 {
		return used + sep + ui.Bytes(int64(limit)<<20)
	}
	return used
}

// containerStatusLines are what status says of the container machine m
// beside the settings: whether it allows user namespaces (only for
// features that need them) and, without sudo, no_new_privs; nothing for
// one of an older vmchamp without the labels.
func containerStatusLines(m *engine.Machine) []kvPair {
	var ls []kvPair
	switch m.Labels[engine.UserNSLabel] {
	case "true":
		ls = append(ls, kvPair{"userns", "yes" + ui.Aside("a feature needs them (rootless containers, browser sandboxes)")})
	case "false":
		ls = append(ls, kvPair{"userns", "no" + ui.Aside("unshare -U refused; the features podman and chrome turn them on")})
	}
	if m.Labels[engine.NoNewPrivsLabel] == "true" {
		ls = append(ls, kvPair{"setuid", "off" + ui.Aside("no-new-privileges: no setuid program raises anything")})
	}
	return ls
}

// stop stops the project's machine, and its vmchamp-open bridge; it keeps
// everything, start starts it again.
func stop(ctx context.Context, args []string) error {
	p, _, err := load(ctx, newFlags("stop"), args)
	if err != nil {
		return err
	}
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := ownVM(ctx, p, task.Log())
	if err != nil {
		return err
	}
	switch {
	case m == nil:
		task.Stop()
		fmt.Println(p.Name + " has no machine")
		return nil
	case !m.Running():
		task.Stop()
		fmt.Printf("%s is %s already\n", p.Name, m.State)
		return nil
	}
	task.Phase("stopping")
	stopBridge(task, p)
	if err := engine.BackendOf(m).Stop(ctx, task.Log(), p.VM()); err != nil {
		return err
	}
	task.Stop()
	fmt.Println("stopped " + p.Name)
	return nil
}

// pull fetches the branches of a cloned project's machine, and what is
// not committed there, into branches of the project's repo (pullClone):
// fetch only, nothing goes into the machine. A stopped machine is
// started for it and stopped again.
func pull(ctx context.Context, args []string) error {
	p, home, err := load(ctx, newFlags("pull"), args)
	if err != nil {
		return err
	}
	if !cloned(p) {
		return fmt.Errorf("%s is not cloned: its /work is the project directory itself, nothing to pull (clone is chosen in vmchamp setup)", p.Name)
	}
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := ownVM(ctx, p, task.Log())
	if err != nil {
		return err
	}
	what, notes, booted, err := pullClone(ctx, task, p, m, home)
	if booted {
		task.Phase("stopping")
		if serr := engine.BackendOf(m).Stop(ctx, task.Log(), p.VM()); serr != nil && err == nil {
			err = fmt.Errorf("stopping it again: %w", serr)
		}
	}
	if err != nil {
		return err
	}
	task.Stop()
	if what == "" {
		what = p.Name + "'s home has no repo of the machine yet, nothing to pull: vmchamp start first"
	}
	fmt.Println(what)
	for _, note := range notes {
		ui.Warn(os.Stdout, "%s", note)
	}
	return nil
}

// otherProject says why p, named on the command line, is not the project of
// the current directory; "" if it is.
func otherProject(p *project.Project) string {
	if p.Dir == "" {
		return p.Name + " is a scratch machine"
	}
	if cur, err := findProject("."); err != nil || cur.Dir != p.Dir {
		return fmt.Sprintf("%s is the machine of %s, not of this directory", p.Name, p.Dir)
	}
	return ""
}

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

func plural(n int, s string) string {
	if n == 1 {
		return s
	}
	return s + "s"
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

// projectNetwork is the network mode of p's settings, the default
// backend's default without any, "" if they cannot be read.
func projectNetwork(p *project.Project) string {
	path, err := p.SettingsFile()
	if err != nil {
		return ""
	}
	s, err := settings.Load(path)
	switch {
	case err != nil:
		return ""
	case s == nil:
		return engine.DefaultNetwork(engine.Backends[0])
	}
	return s.Network
}

// sshConfig is status --ssh-config: it prints the ssh config entry of p's
// machine, for ssh or an editor outside vmchamp.
func sshConfig(ctx context.Context, p *project.Project, home string) error {
	// What the backend says goes to stderr: stdout is the entry.
	m, err := ownVM(ctx, p, os.Stderr)
	if err != nil {
		return err
	}
	if m == nil || !m.HasSSH() {
		return fmt.Errorf("%s is not there: run vmchamp start first", p.VM())
	}
	key, _, err := runcfg.EnsureKey(home)
	if err != nil {
		return err
	}
	agent := false
	if path, err := p.SettingsFile(); err == nil {
		if s, err := settings.Load(path); err == nil && s != nil {
			agent = s.SSHAgent
		}
	}
	// Where the root key is, made or not: status writes no file. A
	// machine started by this vmchamp has it.
	h := sshHost(p, m, key, agent)
	if dir, err := project.KeysDir(); err == nil {
		h.RootIdentityFile = runcfg.RootKeyFile(dir)
	}
	// The known_hosts start writes (writeSSHConfig), written here too:
	// the entry printed works without a start under this home (the
	// machine's public key only).
	h.HostKeyAlias, h.KnownHostsFile = m.Name, knownHostsPath(home, p.Name)
	if err := h.Check(); err != nil {
		return err
	}
	if err := writeKnownHosts(home, m, h); err != nil {
		return err
	}
	fmt.Print(runcfg.SSHConfig(h))
	return nil
}

// connect opens the engine to build with (the host's or the builder VM,
// see engine.Connect). Call done once finished with it. What it takes
// long for (starting the builder VM, waiting for another vmchamp) shows
// on t's line.
func connect(ctx context.Context, t *ui.Task) (cli *docker.Client, done func(), err error) {
	t.Phase("connecting to the engine")
	cli, _, done, err = engine.Connect(ctx, t.Log())
	return cli, done, err
}

// engineConn is the engine a start builds with; vm, on the vm backend,
// also makes the base disks (in the QEMU builder).
type engineConn struct {
	cli    *docker.Client
	vm     *engine.VMEngine
	engine string // what its bases are recorded under: engine.BaseEngine
}

// connectFor is connect for a machine of backend: one made of a disk
// (Caps.Artifact, vm) has engine.ConnectVM's, which makes the disks.
func connectFor(ctx context.Context, t *ui.Task, backend string) (*engineConn, func(), error) {
	if engine.CapsOf(backend).Artifact != engine.ArtifactDisk {
		cli, done, err := connect(ctx, t)
		if err != nil {
			return nil, nil, err
		}
		id, err := engine.BaseEngine(cli)
		if err != nil {
			done()
			return nil, nil, err
		}
		return &engineConn{cli: cli, engine: id}, done, nil
	}
	t.Phase("connecting to the engine")
	e, err := engine.ConnectVM(ctx, t.Log())
	if err != nil {
		return nil, nil, err
	}
	id, err := engine.BaseEngine(e.Cli)
	if err != nil {
		e.Close()
		return nil, nil, err
	}
	return &engineConn{cli: e.Cli, vm: e, engine: id}, e.Close, nil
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

// plainWord is a word the shell takes as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./~+:@%-]+$`)

// shellWord is s quoted for the shell where it needs it.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return shq.Quote(s)
}

// baseRef is the base image p's machine is made of, with what s takes
// over from the host.
func baseRef(p *project.Project, s *settings.Settings) string {
	_, hash := plan.BaseDockerfile(p, s.Linux(), s.Image(), vmBase(s))
	return plan.BaseImage(hash)
}

// baseOwner is engine.Base.Owner for p's user and s's Linux, the kind of
// base (a vm's or a container's) and its variant (s's timezone and
// locale, plan.BaseVariant): a new base replaces the records of the same
// owner only, so projects with another timezone or locale keep theirs.
func baseOwner(p *project.Project, s *settings.Settings) string {
	o := plan.BaseUser(p) + "/" + s.Linux().Name
	if vmBase(s) {
		o += "/" + plan.BaseKindVM
	}
	return o + "/" + plan.BaseVariant(s.Image())
}

// vmBase tells whether s's machine boots a VM base (plan.BaseDockerfile's
// vm): one made of a disk (Caps.Artifact; the vm backend).
func vmBase(s *settings.Settings) bool {
	return engine.CapsOf(s.Backend).Artifact == engine.ArtifactDisk
}

// vmDiskOptions are the base disk's options for s's Linux.
func vmDiskOptions(s *settings.Settings) engine.MkdiskOptions {
	return engine.MkdiskOptions{Ext4Opts: s.Linux().Ext4Opts(), Resolved: s.Linux().Resolved()}
}

// ensureVMDisk gives b, the record of image ref, its disk (made in the
// builder of c if it has none) and records it. Making it lets go of the
// host's engine (engine.MakeVMBase): c.cli is not to be used after it.
func ensureVMDisk(ctx context.Context, t *ui.Task, c *engineConn, s *settings.Settings, ref string, b engine.Base, replace bool) (engine.Base, error) {
	if _, ok := engine.VMBaseOf(b); ok {
		return b, nil
	}
	t.Phase("making the disk")
	disk, err := c.vm.MakeVMBase(ctx, ref, b.ID, vmDiskOptions(s))
	if err != nil {
		return engine.Base{}, err
	}
	b.Disk, b.Via = disk, c.vm.Via
	if err := engine.SetBase(c.engine, ref, b, replace); err != nil {
		return engine.Base{}, err
	}
	return b, nil
}

// ownVM returns the project's machine (nil if there is none), on the
// backend its settings name, else on the other one. A machine of the same
// name of another project is an error.
func ownVM(ctx context.Context, p *project.Project, log io.Writer) (*engine.Machine, error) {
	m, err := findVM(ctx, p, savedBackend(p), log)
	if err != nil {
		return nil, err
	}
	return own(p, m)
}

// savedBackend is the backend p's saved settings name, vm without (or
// with settings that do not parse).
func savedBackend(p *project.Project) string {
	if path, err := p.SettingsFile(); err == nil {
		if s, err := settings.Load(path); err == nil && s != nil {
			return s.Backend
		}
	}
	return engine.BackendVM
}

// findVM returns p's machine on backend want, its errors errors; without
// one there, the one of the other backend (a backend changed in setup), as
// far as it tells without failing.
func findVM(ctx context.Context, p *project.Project, want string, log io.Writer) (*engine.Machine, error) {
	b, err := engine.BackendNamed(want)
	if err != nil {
		return nil, err
	}
	m, err := b.VM(ctx, log, p.VM())
	if err != nil || m != nil {
		return m, err
	}
	// The other backends'; on a host engine's (docker) also p's
	// container on another engine than this run's (settings that record
	// none).
	registerSavedEngines()
	var others []engine.Machine
	for _, o := range engine.Registered() {
		if o.Name() == want && !o.Caps().HostEngine {
			continue
		}
		ms, _ := o.Machines(ctx)
		others = append(others, ms...)
	}
	if i := slices.IndexFunc(others, func(m engine.Machine) bool { return m.Name == p.VM() }); i >= 0 {
		m := &others[i]
		if m.Backend == want && m.Caps().HostEngine && m.Engine.Host != "" && takenBy(p, m) == "" {
			// The rest of the run on its engine too.
			engine.UseEndpoint(m.Engine)
		}
		return m, nil
	}
	return nil, nil
}

// installedMachines are the machines of all backends (engine.Registered,
// in their order): the vm machines (err, if they cannot be listed) and
// the containers of the host's engines (Caps.HostEngine; cerr, if the
// engine fails; none without an engine).
//
// The backends are asked at once.
func installedMachines(ctx context.Context) (ms []engine.Machine, err, cerr error) {
	registerSavedEngines()
	bs := engine.Registered()
	got := make([][]engine.Machine, len(bs))
	errs := make([]error, len(bs))
	var wg sync.WaitGroup
	for i, b := range bs {
		wg.Go(func() { got[i], errs[i] = b.Machines(ctx) })
	}
	wg.Wait()
	for i, b := range bs {
		ms = append(ms, got[i]...)
		if b.Caps().HostEngine {
			cerr = cmp.Or(cerr, errs[i])
		} else {
			err = cmp.Or(err, errs[i])
		}
	}
	return ms, err, cerr
}

// own returns m, the VM of p's name or nil, unless it is another
// project's: that is an error.
func own(p *project.Project, m *engine.Machine) (*engine.Machine, error) {
	if m == nil {
		return nil, nil
	}
	if who := takenBy(p, m); who != "" {
		return nil, &takenError{p: p, who: who}
	}
	return m, nil
}

// takenError is own's error: the machine of p's name is who's.
type takenError struct {
	p   *project.Project
	who string
}

func (e *takenError) Error() string {
	fix := ui.Cyan("vmchamp setup "+e.p.Dir) + " gives this project another name"
	if e.p.Dir == "" {
		fix = "pick another name"
	}
	return fmt.Sprintf("the name %s is taken by %s: %s", e.p.Name, e.who, fix)
}

// takenBy is owner(m) if m, the VM of p's name, is not p's; "" if it is.
func takenBy(p *project.Project, m *engine.Machine) string {
	if p.Dir == "" && m.Labels[engine.ScratchLabel] == "true" || p.Dir != "" && m.Labels[engine.ProjectLabel] == p.Dir {
		return ""
	}
	return owner(m)
}

// owner says whose machine m is: its project directory, or scratch.
func owner(m *engine.Machine) string {
	switch {
	case m.Labels[engine.ProjectLabel] != "":
		return m.Labels[engine.ProjectLabel]
	case m.Labels[engine.ScratchLabel] == "true":
		return "scratch"
	}
	return "a machine not made by this vmchamp"
}

// baseSource is where a new machine comes from: a vm machine from the
// base disk (disk), a container from the image in the engine.
type baseSource struct {
	base   engine.Base
	engine string             // the engine base is recorded under (engine.BaseEngine)
	disk   engine.VMBaseFiles // the vm backend's: the disk its overlay is on (the base's, a layer's)
	image  string             // a container's image: the base's ref, a layer's (layerSource)
	layer  string             // the key of the features' layer it is of, "" none
}

// labels are the labels a machine of src gets for what it is made of:
// hash and the base image ref's.
func (src *baseSource) labels(hash, ref string) map[string]string {
	l := map[string]string{plan.HashLabel: hash, imageLabel: src.base.ID, builtLabel: src.base.Built, refLabel: ref}
	maps.Copy(l, madeByLabels())
	if src.engine != "" {
		l[engineLabel] = src.engine
	}
	if src.layer != "" {
		l[plan.LayerLabel] = src.layer
	}
	return l
}

// findBase finds the base image ref for a new machine of p: for vm the
// base disk of the newest recorded image (of any engine), without the
// engine; else the image in the engine (cli), built first if it is not
// there (and for vm its disk made). A container is always of the
// engine's image. Before the engine it takes the base's lock (lock) and
// looks again: a run that built it meanwhile recorded it.
func findBase(ctx context.Context, t *ui.Task, lock func() error, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, ref string) (*baseSource, error) {
	recorded := func() *baseSource {
		if eng, b, ok := engine.NewestBase(ref); ok && vmBase(s) {
			if f, ok := engine.VMBaseOf(b); ok {
				return &baseSource{base: b, engine: eng, disk: f}
			}
		}
		return nil
	}
	if src := recorded(); src != nil {
		return src, nil
	}
	// Again once it is this run's: another may have made it meanwhile.
	if err := lock(); err != nil {
		return nil, err
	}
	if src := recorded(); src != nil {
		return src, nil
	}
	c, err := cli()
	if err != nil {
		return nil, err
	}
	img, err := engine.Image(c.cli, ref)
	if err != nil {
		return nil, err
	}
	var b engine.Base
	if img == nil {
		t.Phase("building the image")
		if b, err = buildBase(ctx, t, c, p, s); err != nil {
			return nil, err
		}
	} else {
		b = baseRecord(p, s, img)
		if old, ok := engine.LookupBase(c.engine, ref); ok && old.ID == b.ID {
			b.Snoozed = old.Snoozed // start records b again after the stream
			b.Disk, b.Via = old.Disk, old.Via
			b.From, b.Local = old.From, old.Local
		} else {
			// Built by an older vmchamp, or its record is gone.
			if err := engine.SetBase(c.engine, ref, b, false); err != nil {
				t.Warn("recording the image: %v", err)
			}
		}
	}
	if vmBase(s) {
		if b, err = ensureVMDisk(ctx, t, c, s, ref, b, false); err != nil {
			return nil, err
		}
		f, _ := engine.VMBaseOf(b)
		return &baseSource{base: b, engine: c.engine, disk: f}, nil
	}
	return &baseSource{base: b, engine: c.engine, image: ref}, nil
}

// baseRecord is the engine.Base of img, p's base image for s.
func baseRecord(p *project.Project, s *settings.Settings, img *docker.Image) engine.Base {
	return engine.Base{ID: img.ID, Built: img.Created.UTC().Format(time.RFC3339), Owner: baseOwner(p, s)}
}

// fromText is what status says of the distro image base b was built
// from: verbose its digest, and always if the pull had failed.
func fromText(b engine.Base, verbose bool) string {
	switch {
	case b.From == "":
		return ""
	case b.Local:
		return " · from the local " + b.From + " (the pull had failed: vmchamp self rebuild)"
	case verbose:
		return " · from " + b.From
	}
	return ""
}

// offerRebuild asks, before start uses ref's base image, whether to rebuild
// it once it is older than baseMaxAge: yes builds it now (a machine of the
// old one is then outdated, replaceReasons; it returns the new image's ID), no asks again at the next start,
// w not before baseMaxAge has passed. Without a terminal, without a record
// of the base (an older vmchamp built it) or with m running, which a new
// image would not reach, it only hints at vmchamp self rebuild. The
// record is that of m's engine (machineBase), without m the newest of any
// engine.
func offerRebuild(ctx context.Context, t *ui.Task, cli func() (*engineConn, error), p *project.Project, s *settings.Settings, ref string, m *engine.Machine) (string, error) {
	var (
		eng string
		b   engine.Base
		ok  bool
	)
	if m != nil {
		eng, b, ok = machineBase(m, ref)
	} else {
		eng, b, ok = engine.NewestBase(ref)
	}
	if !ok && m != nil {
		b.Built = m.Labels[builtLabel]
	}
	built, stale := staleSince(b, time.Now())
	if !stale {
		return "", nil
	}
	if !ok || !ui.Interactive() || (m != nil && m.Running()) {
		t.Hint("the image was built %s · %s for fresh packages", ui.Ago(built), ui.Cyan(rebuildCommand(s)))
		return "", nil
	}
	q := fmt.Sprintf("The image was built %s. Rebuild it now with fresh packages?", ui.Ago(built))
	a, err := askRebuild(ctx, t, q)
	if err != nil {
		return "", err
	}
	switch a {
	case "y":
		c, err := cli()
		if err != nil {
			return "", err
		}
		t.Phase("building the image")
		nb, err := buildBase(ctx, t, c, p, s)
		return nb.ID, err
	case "w":
		b.Snoozed = time.Now().UTC().Format(time.RFC3339)
		if err := engine.SetBase(eng, ref, b, false); err != nil {
			t.Warn("recording not to ask again: %v", err)
		}
	}
	return "", nil
}

// staleSince returns when b was built, and whether start offers to rebuild it
// at now: it is older than baseMaxAge, and start was not told to wait within
// the last baseMaxAge.
func staleSince(b engine.Base, now time.Time) (time.Time, bool) {
	built, err := time.Parse(time.RFC3339, b.Built)
	if err != nil || now.Sub(built) <= baseMaxAge {
		return built, false
	}
	if w, err := time.Parse(time.RFC3339, b.Snoozed); err == nil && now.Sub(w) < baseMaxAge {
		return built, false
	}
	return built, true
}

// askRebuild asks q, offerRebuild's or offerNewerBase's question, until
// it gets y, n (also an empty line) or w.
func askRebuild(ctx context.Context, t *ui.Task, q string) (string, error) {
	defer t.Ask()()
	q += " " + ui.Dim("(w: don't ask for 7 days)")
	for {
		a, err := ui.Ask(ctx, stdin, os.Stdout, q, "y/N/w")
		if err != nil {
			return "", err
		}
		switch strings.ToLower(a) {
		case "y", "yes", "j", "ja":
			return "y", nil
		case "y/n/w", "n", "no", "nein":
			return "n", nil
		case "w":
			return "w", nil
		}
		fmt.Println("    " + ui.Dim("y, n or w"))
	}
}

// baseMaxAge is how old a base image gets before start offers to rebuild it,
// for the packages of the day.
const baseMaxAge = 7 * 24 * time.Hour

// buildBase builds p's base image for s from scratch, pulling the distro's
// image first so that it is fresh too, and records it (engine.SetBase),
// in place of the user's other bases of that Linux, kind and variant
// (baseOwner). On a terminal it shows on t's line, with verbose its whole
// output instead. The previous image of the tag goes if nothing uses it
// any more (RemoveIfUntagged), and so do the tags of the user's other
// bases of that Linux, kind and variant.
func buildBase(ctx context.Context, t *ui.Task, c *engineConn, p *project.Project, s *settings.Settings) (engine.Base, error) {
	d, cli := s.Linux(), c.cli
	logPath, err := p.BuildLogFile()
	if err != nil {
		return engine.Base{}, err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return engine.Base{}, err
	}
	log, err := os.Create(logPath)
	if err != nil {
		return engine.Base{}, err
	}
	defer log.Close()
	sp := t.Spinner()
	if verbose && sp != nil {
		defer t.Pause()()
		sp = nil
	}

	df, hash := plan.BaseDockerfile(p, d, s.Image(), vmBase(s))
	ref := plan.BaseImage(hash)
	old, err := engine.Image(cli, ref)
	if err != nil {
		return engine.Base{}, err
	}
	oldFrom, err := engine.Image(cli, d.From)
	if err != nil {
		return engine.Base{}, err
	}
	pulled := true
	if err := engine.Pull(ctx, cli, d.From, sp, t.Out()); err != nil {
		if ctx.Err() != nil {
			return engine.Base{}, ctx.Err()
		}
		// Offline, say: build from what the engine has, if anything.
		pulled = false
		if oldFrom == nil {
			t.Warn("%v, and there is no local %s to build from", err, d.From)
		} else {
			t.Warn("%v: building from the local %s (%s), which may lack the latest security updates; %s once the pull works", err, d.From, engine.ImageAge(oldFrom, d.From), ui.Cyan(rebuildCommand(s)))
		}
	}
	err = engine.Build(ctx, cli, engine.BuildOptions{
		// The base takes nothing from the context: a scratch machine has none.
		Dockerfile: df, Context: cmp.Or(p.Dir, os.TempDir()), OutRef: ref,
		WorkingDir: plan.WorkDir,
		Log:        log, LogPath: logsCommand(p, "build"), Verbose: verbose, Spinner: sp, Out: t.Out(),
	})
	if err != nil {
		return engine.Base{}, err
	}
	img, err := engine.Image(cli, ref)
	if err != nil {
		return engine.Base{}, err
	}
	if img == nil {
		return engine.Base{}, fmt.Errorf("%s is gone right after the build", ref)
	}
	b := baseRecord(p, s, img)
	if from, err := engine.Image(cli, d.From); err == nil && from != nil {
		b.From = cmp.Or(engine.RepoDigest(from, d.From), from.ID)
	}
	b.Local = !pulled
	kind := "!" + plan.BaseKindLabel
	if vmBase(s) {
		kind = plan.BaseKindLabel + "=" + plan.BaseKindVM
	} else if err := engine.SetBase(c.engine, ref, b, true); err != nil {
		return engine.Base{}, err
	}
	// The clean-up only goes to the log. Before a vm's disk: making it
	// lets go of the host's engine (MakeVMBase).
	if old != nil && old.ID != img.ID {
		engine.RemoveIfUntagged(ctx, cli, old.ID, log)
	}
	// The user's bases of an older vmchamp (other base instructions) of
	// the same variant: a machine's image of one may still sit on it,
	// which then only loses its tag. Those of another timezone or locale
	// are other projects' (baseOwner), they stay.
	variant := plan.BaseVariantLabel + "=" + plan.BaseVariant(s.Image())
	engine.RemoveTags(ctx, cli, plan.BaseRepo, ref, []string{plan.BaseUserLabel + "=" + plan.BaseUser(p), plan.BaseDistroLabel + "=" + d.Name, kind, variant}, log)
	// The features' layers of the bases that went (those a container
	// uses stay).
	engine.PruneLayerImages(ctx, cli, log)
	// The distro image the pull moved d.From away from; last, after the
	// bases built on it. Still tagged (no newer one) or a parent of
	// another image, the engine keeps it.
	if oldFrom != nil {
		engine.RemoveIfUntagged(ctx, cli, oldFrom.ID, log)
	}
	if vmBase(s) {
		return ensureVMDisk(ctx, t, c, s, ref, b, true)
	}
	return b, nil
}

// sshHost is the ssh config entry of p's machine m: vmchamp internal ssh-stdio
// as the ProxyCommand, for every route (engine.DialSSH: the port on
// 127.0.0.1, vsock, sshd in an isolated container), so that ssh to a
// machine that is not running says so, with what to run, the same
// everywhere. Port is the port, if any, for what shows it.
func sshHost(p *project.Project, m *engine.Machine, key string, agent bool) runcfg.SSHHost {
	h := runcfg.SSHHost{Alias: p.Name, User: userOf(p, m), Port: m.SSHPort(), IdentityFile: key, ForwardAgent: agent}
	if m.HasSSH() {
		h.ProxyCommand = sshStdioCommand(m)
	}
	return h
}

// sshConfigPath is the ssh config entry of project name.
func sshConfigPath(home, name string) string {
	return filepath.Join(runcfg.SSHDir(home), name+".conf")
}

// knownHostsPath is the known_hosts of project name's machine, beside its
// entry (which names it): the host key vmchamp made for the machine, the
// only one ssh takes (runcfg.SSHConfig). The include matches *.conf only.
func knownHostsPath(home, name string) string {
	return filepath.Join(runcfg.SSHDir(home), name+".known_hosts")
}

// writeSSHConfig writes ~/.ssh/vmchamp/<name>.conf. Of the user's own
// ~/.ssh/config, start touches only the Include line (ensureInclude).
func writeSSHConfig(p *project.Project, home string, m *engine.Machine, key string, agent bool) (string, error) {
	if err := os.MkdirAll(runcfg.SSHDir(home), 0o700); err != nil {
		return "", err
	}
	h, err := withRootKey(sshHost(p, m, key, agent))
	if err != nil {
		return "", err
	}
	// The machine's pinned host key, written at each start: a machine
	// made anew brings its new key, no prompt.
	h.HostKeyAlias, h.KnownHostsFile = m.Name, knownHostsPath(home, p.Name)
	if err := h.Check(); err != nil {
		return "", err
	}
	if err := writeKnownHosts(home, m, h); err != nil {
		return "", err
	}
	path := sshConfigPath(home, p.Name)
	return path, writeChanged(path, []byte(runcfg.SSHConfig(h)))
}

// writeChanged writes b to path (0600) unless the file already holds
// exactly b with that mode: status --ssh-config writes nothing then.
func writeChanged(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() == 0o600 {
			return nil
		}
	}
	return fsutil.WriteFile(path, b, 0o600)
}

// writeKnownHosts writes h's known_hosts (0600): the machine m's pinned
// host key under h's alias.
func writeKnownHosts(home string, m *engine.Machine, h runcfg.SSHHost) error {
	line, err := engine.KnownHosts(m, h.HostKeyAlias)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(runcfg.SSHDir(home), 0o700); err != nil {
		return err
	}
	return writeChanged(h.KnownHostsFile, []byte(line))
}

// rootKey is the root key pair (runcfg.EnsureRootKey), made on first use.
func rootKey() (string, string, error) {
	dir, err := project.KeysDir()
	if err != nil {
		return "", "", err
	}
	return runcfg.EnsureRootKey(dir)
}

// withRootKey is h with the root key, for its NAME.root alias.
func withRootKey(h runcfg.SSHHost) (runcfg.SSHHost, error) {
	priv, _, err := rootKey()
	h.RootIdentityFile = priv
	return h, err
}

// execSSH replaces vmchamp with ssh into the VM, in /work; a scratch
// machine has none (its image's /work is empty, not kept): in the home,
// as its script runs. -F uses only vmchamp's entry, so it works without
// the Include in ~/.ssh/config.
func execSSH(conf, alias string, scratch bool) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	cd := "cd " + plan.WorkDir + " 2>/dev/null; "
	if scratch {
		cd = ""
	}
	argv, env := sshArgs(conf, alias, cd+`exec "$SHELL" -l`, ui.Theme(), os.Environ())
	return syscall.Exec(ssh, argv, env)
}

// sshArgs are execSSH's ssh command line and environment (env, the
// host's): with theme (ui.Theme; "": not known) the machine's shell
// gets it as ui.ThemeEnv (SendEnv; the machine's sshd accepts it), for
// the prompt's colors, and the session first remembers it in the
// machine (plan.RememberTheme, in the same ssh: no round trip of its
// own) for a later plain ssh NAME and vmchamp-info.
func sshArgs(conf, alias, command, theme string, env []string) ([]string, []string) {
	argv := []string{"ssh", "-F", conf, "-t"}
	if theme != "" {
		env = append(slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, ui.ThemeEnv+"=") }),
			ui.ThemeEnv+"="+theme)
		argv = append(argv, "-o", "SendEnv="+ui.ThemeEnv)
		command = plan.RememberTheme(theme) + command
	}
	return append(argv, alias, command), env
}

// ensureInclude puts vmchamp's Include into ~/.ssh/config, quietly, so
// that `ssh <name>` (and editors) work outside vmchamp; only if it
// cannot, it says how to.
func ensureInclude(t *ui.Task, p *project.Project, home string) {
	if _, err := runcfg.EnsureInclude(home); err != nil {
		t.Warn("%v: for ssh %s outside vmchamp, add as first line of ~/.ssh/config: %s", err, p.Name, ui.Cyan(runcfg.IncludeLine))
	}
}

// noSudo tells whether m was made without sudo for its user (setting
// sudo no): as it was made, not as setup says now, which takes a new
// machine.
func noSudo(m *engine.Machine) bool { return m.Labels[engine.SettingLabel("sudo")] == "false" }
