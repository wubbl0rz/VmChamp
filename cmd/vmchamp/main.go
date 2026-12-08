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
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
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

// stdin is shared by all questions: two buffered readers on it would each
// swallow the other's answers.
var stdin = bufio.NewReader(os.Stdin)

// verbose is the --verbose of start and scratch: the whole output of a
// build as it comes, instead of the progress line.
var verbose bool

// recreate is the --recreate of start and scratch: this project's
// machine anew, its features installed anew, on the newest base.
var recreate bool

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

func plural(n int, s string) string {
	if n == 1 {
		return s
	}
	return s + "s"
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

// plainWord is a word the shell takes as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./~+:@%-]+$`)

// shellWord is s quoted for the shell where it needs it.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return shq.Quote(s)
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

// noSudo tells whether m was made without sudo for its user (setting
// sudo no): as it was made, not as setup says now, which takes a new
// machine.
func noSudo(m *engine.Machine) bool { return m.Labels[engine.SettingLabel("sudo")] == "false" }
