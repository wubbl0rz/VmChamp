// vmchamp runs a dev machine for the project in the current directory and
// connects to it with ssh. The machine is a shared Debian base with the
// user's account plus the features chosen in setup; start puts per-project
// bits in with the backend's exec (ssh for a VM, the engine's for a container).
//
// Output stays quiet on success: one redrawing progress line (ui.Task) and
// one result line. Project commands take the machine as -m NAME|DIR, a
// machine name or a project directory (see target).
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
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// aliases are alternative command names, used by main and completion.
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
		"features":   features,
		"mounts":     mountsCmd,
		"auth":       authCmd,
		"completion": completion,
		"skill":      runSkill,
		"help":       helpCmd,
		"unattended": unattended, // for programs: only its own help page
		// hidden for now: only its own help page
		"fork": forkCmd,
		// hidden: dispatched to internalCommands below
		"internal": nil,
	}
	args := os.Args[1:]
	if len(args) > 0 {
		if a, ok := aliases[args[0]]; ok {
			args[0] = a
		}
	}
	switch {
	case len(args) == 0:
		overview(os.Stderr)
		os.Exit(2)
	case isHelp(args[0]):
		overview(os.Stdout)
		return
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
	// start -- COMMAND: vmchamp's failures exit 255, apart from the codes
	// of the command.
	runMode = runsCommand(args[0], args[1:])
	if err := notAsRoot(args[0], args[1:]); err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(failCode(1))
	}
	if args[0] == "internal" {
		cmd, args = internalCommand(args[1:])
	}
	// Host commands check $VMCHAMP_ENGINE, secure the cache dir (0700) and
	// read the config. Skipped for help, completion, skill, --help, guest commands,
	// manpages (a package build's), self upgrade (may run as root) and self
	// config (edit must be able to fix a config that does not parse).
	if args[0] != "help" && args[0] != "completion" && args[0] != "complete" && args[0] != "skill" && args[0] != "manpages" && !selfConfigArgs(args[0], args[1:]) && !inGuest[args[0]] && !confined[args[0]] && !selfUpgradeArgs(args[0], args[1:]) && !slices.ContainsFunc(beforeDash(args[1:]), isHelp) {
		if err := engine.CheckEngineEnv(); err != nil {
			ui.Problem(os.Stderr, ui.KindError, err.Error(), "unset "+engine.EngineEnv+" · or export "+engine.EngineEnv+"="+engine.EngineEnvVM)
			os.Exit(failCode(1))
		}
		if err := engine.SecureCacheRoot(); err != nil {
			ui.Error(os.Stderr, err)
			os.Exit(failCode(1))
		}
		if err := loadConfig(); err != nil {
			ui.Error(os.Stderr, err)
			os.Exit(failCode(1))
		}
	}
	if inGuest[args[0]] {
		guestTheme()
	}
	ctx, cancel := commandContext()
	defer cancel()
	if err := cmd(ctx, args[1:]); err != nil {
		if errors.Is(err, errSavedOnly) {
			fmt.Println(ui.Dim("not started")) // the first setup saved: Save, not Save and start
			if runMode {
				os.Exit(ownExit) // the command did not run
			}
			return
		}
		if errors.Is(err, ui.ErrCancelled) {
			// Esc or Ctrl+C in a form, which said so: exit as on Ctrl+C.
			os.Exit(130)
		}
		if ctx.Err() != nil {
			// Ctrl+C, SIGTERM or SIGHUP: the error it caused says less.
			ui.Error(os.Stderr, errors.New("interrupted"))
			os.Exit(130)
		}
		ui.Error(os.Stderr, err)
		os.Exit(failCode(1))
	}
}

// confined are the internal commands that run with next to no environment
// and in reach of no config (runConfine, runNetdCaged).
var confined = map[string]bool{"confine": true, "netd-caged": true}

// loadConfig reads vmchamp's config (project.ConfigFile) for host commands.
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
		return brokenConfig(path, err)
	}
	project.UserName = c.User
	engine.VirtiofsdSandbox = c.VirtiofsdSandbox
	ui.SetTheme(c.Theme)
	globalMounts, _ = mounts.ParseList(c.Mounts) // Parse checked it
	settings.GlobalMounts = globalMounts
	return nil
}

// load parses the flags and finds the project -m names (target), or the
// current directory's; it adds -m to fl if fl lacks it. The command takes
// no positionals. --help prints the help page and exits.
func load(ctx context.Context, fl *flag.FlagSet, args []string) (*project.Project, string, error) {
	if fl.Lookup("machine") == nil {
		machineFlag(fl)
	}
	noArgs(ctx, fl.Name(), parseInterspersed(fl, args))
	return loadTarget(ctx, fl)
}

// loadPairs is load for a command that takes setup's KEY=VALUE too
// (start): pairs are those, checked; nil if there are none.
func loadPairs(ctx context.Context, fl *flag.FlagSet, args []string) (p *project.Project, home string, pairs []string, err error) {
	pos, pairs := splitPairs(parseInterspersed(fl, args))
	noArgs(ctx, fl.Name(), pos)
	checkPairs(fl.Name(), pairs)
	p, home, err = loadTarget(ctx, fl)
	return p, home, pairs, err
}

// loadTarget is load once fl (with -m) is parsed.
func loadTarget(ctx context.Context, fl *flag.FlagSet) (*project.Project, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	arg := fl.Lookup("machine").Value.String()
	var p *project.Project
	if strings.HasPrefix(fl.Name(), "internal ") {
		// vmchamp itself: the login machine's bridge too.
		p, err = targetOf(ctx, arg, targetOpts{login: true})
	} else {
		p, err = target(ctx, arg)
	}
	if err != nil {
		return nil, "", err
	}
	engine.SetLockOwner(fl.Name() + " " + p.Name)
	return p, home, nil
}

// target is the project arg (-m) names. An invalid machine name (with /
// or ., or "") is a directory; else the machine of that name, else the project
// whose saved settings have it (no machine yet), else a directory of that
// name, else a scratch machine with settings but no machine yet.
//
// The login machine and the builder vm are vmchamp's own: target refuses
// them, and a project with a reserved name (project.Reserved,
// reservedName, reservedScratch).
func target(ctx context.Context, arg string) (*project.Project, error) {
	return targetOf(ctx, arg, targetOpts{})
}

// targetOpts loosen target's refusals.
type targetOpts struct {
	// rename is the name setup gives the project (name=): it takes a
	// reserved name off a project.
	rename string
	// reserved lets rm reach a project with a reserved name: its own
	// files go, the login machine stays (ownVM: taken).
	reserved bool
	// login lets vmchamp itself reach the login machine (internal
	// commands, logs --auth).
	login bool
}

// targetOf is target with o.
func targetOf(ctx context.Context, arg string, o targetOpts) (*project.Project, error) {
	login, rename := o.login, o.rename
	if arg == project.LoginName && !login {
		return nil, errLoginManaged
	}
	if arg == project.BuilderName {
		return nil, errBuilderManaged
	}
	p, err := findTarget(ctx, arg)
	if err != nil && arg == project.LoginName {
		return nil, fmt.Errorf("no login machine yet: %s · makes it", ui.Cyan("vmchamp auth claude login"))
	}
	if err != nil {
		return nil, err
	}
	switch {
	case p.IsLogin() && !login:
		return nil, errLoginManaged
	case p.Dir != "" && project.Reserved(p.Name) && !o.reserved && (rename == "" || project.Reserved(rename)):
		return nil, reservedName(p)
	case p.Dir == "" && !p.IsLogin() && project.Reserved(p.Name) && !o.reserved:
		// A scratch machine whose machine name is vmchamp's (builder in
		// the default setup); rm still reaches one made before.
		return nil, reservedScratch(p.Name)
	}
	// Use the machine's engine from here on, whatever DOCKER_HOST says.
	useSavedEngine(p)
	return p, nil
}

// errLoginManaged refuses the user's command on the login machine.
var errLoginManaged error = loginManagedError{}

type loginManagedError struct{}

func (loginManagedError) Error() string {
	return project.LoginName + " is the login machine of vmchamp auth, vmchamp manages it: " +
		ui.Cyan("vmchamp self repair") + " · removes it, " + ui.Cyan("vmchamp auth") + " shows it"
}

// errBuilderManaged refuses the user's command on the builder vm.
var errBuilderManaged error = builderManagedError{}

type builderManagedError struct{}

func (builderManagedError) Error() string {
	return project.BuilderName + " is the builder vm, vmchamp manages it: " +
		ui.Cyan("vmchamp self repair") + " · removes it, " + ui.Cyan("vmchamp self status") + " shows it"
}

// reservedName refuses the project p, whose name is vmchamp's own
// (project.ReservedWhy).
func reservedName(p *project.Project) error {
	return fmt.Errorf("%s: %s · gives this project another one",
		project.ReservedWhy(p.Name), ui.Cyan("vmchamp setup"+hereOpt(p)+" name=NAME"))
}

// reservedScratch refuses the scratch machine name, vmchamp's own.
func reservedScratch(name string) error {
	switch name {
	case project.LoginName:
		return errLoginManaged
	case project.BuilderName:
		return errBuilderManaged
	}
	return fmt.Errorf("%s: %s · another name", project.ReservedWhy(name), ui.Cyan("vmchamp scratch -m NAME"))
}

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
			// A scratch machine, or one not made by vmchamp: rm can remove it.
			return sp, nil
		}
		if project.NotOurs(dir) {
			// On an engine shared with other host users.
			return nil, fmt.Errorf("the machine %s is another user's (its project %s is not yours to read)", arg, dir)
		}
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			// The directory is gone but the machine is not: rm can remove it.
			return withSavedName(project.At(dir))
		}
		return findProject(dir)
	}
	dir := isDir(arg)
	if dir {
		// Of two projects saved under one name, the one in this directory.
		if p, err := findProject(arg); err == nil && p.Name == arg && hasSettings(p) {
			return p, nil
		}
	}
	if p := projectNamed(arg); p != nil {
		return p, nil
	}
	if dir {
		return findProject(arg)
	}
	if path, err := sp.SettingsFile(); err == nil {
		if _, err := os.Stat(path); err == nil {
			return sp, nil
		}
	}
	return nil, fmt.Errorf("no machine or directory %s: %s", arg, ui.Cyan("vmchamp scratch"+machineOpt(arg))+" · makes a scratch one, vmchamp ls lists the machines")
}

// findProject is project.Find with the machine name from setup. An
// unreadable settings file is left for ensureSettings to report.
func findProject(dir string) (*project.Project, error) {
	p, err := project.Find(dir)
	if err != nil {
		return nil, err
	}
	return withSavedName(p)
}

// withSavedName is p with the machine name from its settings, if any.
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

// projectArgs are the arguments that make load find p again.
func projectArgs(p *project.Project) []string {
	return []string{"-m", cmp.Or(p.Dir, p.Name)}
}

// parseFlags parses args with fl; a bad option is a commandError. --help
// prints the help page and exits.
func parseFlags(fl *flag.FlagSet, args []string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if isHelp(a) {
			// The subcommand's page if the words name one (features test --help).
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

// imageLabel records the ID of the base image a VM was made from, so start
// can tell when a newer base exists (7-day question, self rebuild).
const imageLabel = engine.BaseIDLabel

// builtLabel records when a VM's base image was built (RFC 3339), for the
// rebuild hint.
const builtLabel = "vmchamp.built"

// engineLabel records the engine of a VM's base image (engine.BaseEngine):
// only a newer image of that engine outdates it.
const engineLabel = "vmchamp.engine"

// machineBase looks up ref on m's engine (engineLabel); not ok without the
// label.
func machineBase(m *engine.Machine, ref string) (eng string, b engine.Base, ok bool) {
	e := m.Labels[engineLabel]
	if e == "" {
		return "", engine.Base{}, false
	}
	b, ok = engine.LookupBase(e, ref)
	return e, b, ok
}

// refLabel records the base image ref a machine was made of. A new ref
// alone does not outdate the machine (plan.MachineRev does).
const refLabel = engine.BaseRefLabel

// userLabel records the machine user's name: a different name in the
// config means a new machine (replaceReasons).
const userLabel = "vmchamp.user"

// userOf is the user m was made with (userLabel), which stays until start
// replaces it; p's user without the label.
func userOf(p *project.Project, m *engine.Machine) string {
	if m != nil && m.Labels[userLabel] != "" {
		return m.Labels[userLabel]
	}
	return p.User
}

// stdin is shared by all questions: two buffered readers on it would each
// swallow the other's answers.
var stdin = bufio.NewReader(os.Stdin)

// verbose is --verbose of start and scratch: full build output instead of
// the progress line.
var verbose bool

// recreate is --recreate of start and scratch: a new machine on the newest
// base, features reinstalled.
var recreate bool

// tildeHome abbreviates home in path as ~.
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

// stop stops the project's machine and its vmchamp-open bridge.
func stop(ctx context.Context, args []string) error {
	p, _, err := load(ctx, newFlags("stop"), args)
	if err != nil {
		return err
	}
	return stopProject(ctx, p)
}

// stopProject is stop of p.
func stopProject(ctx context.Context, p *project.Project) error {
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
	// Its sshfs mounts first: without the machine they would hang.
	closed, cerrs := closeSSHFS(p)
	defer printClosed(os.Stdout, closed, cerrs)
	switch {
	case m == nil:
		task.Stop()
		fmt.Println(p.Name + " has no machine")
		return nil
	case !m.Alive():
		task.Stop()
		fmt.Printf("%s is %s already\n", p.Name, m.State)
		sayEndAsks(os.Stdout, p)
		gitCheck(ctx, os.Stderr, p, gitMounts(p, m))
		return nil
	}
	task.Phase("stopping")
	stopBridge(task, p)
	stopKernel(ctx, task, m)
	if err := engine.BackendOf(m).Stop(ctx, task.Log(), p.VM()); err != nil {
		return err
	}
	task.Stop()
	if m.Halted() {
		fmt.Println("stopped " + p.Name + ui.Aside(haltedAside(m)))
	} else {
		fmt.Println("stopped " + p.Name)
	}
	sayEndAsks(os.Stdout, p)
	// What it wrote to .git until now (gitwarn.go).
	gitCheck(ctx, os.Stderr, p, gitMounts(p, m))
	return nil
}

// pull fetches a cloned machine's branches and uncommitted work into the
// project's repo (pullClone); nothing goes into the machine. A stopped
// machine is started for it and stopped again.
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

// otherProject says why p is not the current directory's project; "" if
// it is.
func otherProject(p *project.Project) string {
	if p.Dir == "" {
		return p.Name + " is a scratch machine"
	}
	if cur, err := findProject("."); err != nil || cur.Dir != p.Dir {
		return fmt.Sprintf("%s is the machine of %s, not of this directory", p.Name, p.Dir)
	}
	return ""
}

func plural(n int, s string) string {
	if n == 1 {
		return s
	}
	return s + "s"
}

// projectNetwork is p's network mode: the default backend's default
// without settings, "" if they cannot be read.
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

// connect opens the engine to build with (engine.Connect); call done when
// finished. Slow steps show on t's line.
func connect(ctx context.Context, t *ui.Task) (cli *docker.Client, done func(), err error) {
	t.Phase("connecting to the engine")
	cli, _, done, err = engine.Connect(ctx, t.Log())
	return cli, done, err
}

// engineConn is the engine a start builds with; vm is set on the vm
// backend, which also makes the base disks.
type engineConn struct {
	cli    *docker.Client
	vm     *engine.VMEngine
	engine string // what its bases are recorded under: engine.BaseEngine
}

// connectFor is connect for backend and a machine of the GOARCH arch (""
// the host's); disk backends use engine.ConnectVMFor.
func connectFor(ctx context.Context, t *ui.Task, backend, arch string) (*engineConn, func(), error) {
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
	e, err := engine.ConnectVMFor(ctx, t.Log(), arch)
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

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./~+:@%-]+$`)

// shellWord quotes s for the shell only if needed.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return shq.Quote(s)
}

// ownVM returns the project's machine (nil if none), looking on the saved
// backend first. Another project's machine of the same name is an error.
func ownVM(ctx context.Context, p *project.Project, log io.Writer) (*engine.Machine, error) {
	m, err := findVM(ctx, p, savedBackend(p), log)
	if err != nil {
		return nil, err
	}
	return own(p, m)
}

// savedBackend is the backend in p's settings; vm if none or unreadable.
func savedBackend(p *project.Project) string {
	if path, err := p.SettingsFile(); err == nil {
		if s, err := settings.Load(path); err == nil && s != nil {
			return s.Backend
		}
	}
	return engine.BackendVM
}

// findVM returns p's machine on backend want; else, best effort, one on
// another backend (setup changed the backend).
func findVM(ctx context.Context, p *project.Project, want string, log io.Writer) (*engine.Machine, error) {
	b, err := engine.BackendNamed(want)
	if err != nil {
		return nil, err
	}
	m, err := b.VM(ctx, log, p.VM())
	if err != nil || m != nil {
		return m, err
	}
	// Also look on host engines other than this run's (settings that
	// record no engine).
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
			// Use its engine for the rest of the run.
			engine.UseEndpoint(m.Engine)
		}
		return m, nil
	}
	return nil, nil
}

// installedMachines lists the machines of all backends in parallel. err is
// a vm backend's error, cerr a host engine's.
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
		for _, m := range got[i] {
			// The backends list only this setup's; checked here again,
			// since rm and self uninstall act on this list.
			if engine.OwnSetup(m.Labels) {
				ms = append(ms, m)
			}
		}
		if b.Caps().HostEngine {
			cerr = cmp.Or(cerr, errs[i])
		} else {
			err = cmp.Or(err, errs[i])
		}
	}
	return ms, err, cerr
}

// isLoginMachine tells whether m is this setup's login machine (vmchamp
// auth), vmchamp's own: no list of the user's machines shows it.
func isLoginMachine(m *engine.Machine) bool { return m.Name == project.Login().VM() }

// rulesDirs are the dirs of this setup's rules files (engine.OwnMachine):
// the projects' and the login machine's.
func rulesDirs() []string {
	dir, _ := project.SettingsDir()
	dirs := []string{dir}
	if r, err := project.Login().RulesFile(); err == nil {
		dirs = append(dirs, filepath.Dir(r))
	}
	return dirs
}

// userMachines is ms without the login machine.
func userMachines(ms []engine.Machine) []engine.Machine {
	return slices.DeleteFunc(slices.Clone(ms), func(m engine.Machine) bool { return isLoginMachine(&m) })
}

// own returns m (may be nil) unless it is another project's.
func own(p *project.Project, m *engine.Machine) (*engine.Machine, error) {
	if m == nil {
		return nil, nil
	}
	if who := takenBy(p, m); who != "" {
		return nil, &takenError{p: p, who: who}
	}
	return m, nil
}

// takenError: the machine of p's name belongs to who.
type takenError struct {
	p   *project.Project
	who string
}

func (e *takenError) Error() string {
	fix := ui.Cyan("vmchamp setup"+machineOpt(e.p.Dir)) + " · gives this project another name"
	if e.p.Dir == "" {
		fix = "pick another name"
	}
	return fmt.Sprintf("the name %s is taken by %s: %s", e.p.Name, e.who, fix)
}

// takenBy is owner(m) if m is not p's, else "".
func takenBy(p *project.Project, m *engine.Machine) string {
	if !engine.OwnSetup(m.Labels) {
		// The backends list and find only this setup's machines; whatever
		// got here is still never started, logged in to or removed.
		return "a machine of another vmchamp setup"
	}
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

// noSudo tells whether m was made with setting sudo=no (as made, not as
// the settings say now).
func noSudo(m *engine.Machine) bool { return m.Labels[engine.SettingLabel("sudo")] == "false" }
