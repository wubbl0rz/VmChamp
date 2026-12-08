package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// setup asks the settings of the project anew, proposing the saved ones;
// with KEY=VALUE pairs it sets those keys without asking.
func setup(ctx context.Context, args []string) error {
	args, pairs := splitPairs(args)
	checkPairs(pairs)
	p, _, err := load(ctx, newFlags("setup"), args)
	if err != nil {
		return err
	}
	if pairs == nil && !canAsk() {
		return errors.New(setupNeedsTerminal(p))
	}
	if err := checkPlace(ctx, p); err != nil {
		return err
	}
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	cur, err := settings.Load(path)
	switch {
	case err != nil && pairs != nil:
		return fmt.Errorf("%v; %s without KEY=VALUE asks them anew", err, setupCommand(p))
	case err != nil:
		ui.Warn(os.Stdout, "%v", err)
		cur = nil
	}
	if mode, ok := onlyNetworkPair(pairs); ok && cur != nil {
		// As vmchamp network MODE: saved, and a running machine
		// switches at once where it can.
		return switchNetwork(ctx, termOut(), p, mode)
	}
	if cur != nil {
		// The questions propose them fitted (settings.Proposal).
		fitted := *cur
		if notes := fitted.Fit(settings.DetectHost()); len(notes) > 0 {
			ui.Warn(os.Stdout, "the saved settings do not fit this host: %s", strings.Join(notes, ", "))
		}
	}
	s, err := runSetup(ctx, p, cur, pairs)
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
	// KEY=VALUE asks nothing, with a terminal or without: start asks
	// it then.
	if ms, _, _ := installedMachines(ctx); pairs == nil && otherEngineMachine(p, s, ms) != nil {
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
	if pairs != nil {
		o = offerNone // KEY=VALUE asks nothing: the line below says what applies them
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
	if !canAsk() {
		// As setup: what the machine is (backend, network, ...) is the
		// user's to choose, not a default's.
		return nil, noSettingsError(p)
	}
	return runSetup(ctx, p, nil, nil)
}

// setupNeedsTerminal is setup's refusal without a terminal to ask in:
// the settings are given on the command line then (KEY=VALUE).
func setupNeedsTerminal(p *project.Project) string {
	cmd := "vmchamp setup"
	if otherProject(p) != "" {
		cmd += " " + shellWord(p.Dir)
	}
	return "setup needs a terminal, or settings: " + cmd + " KEY=VALUE…"
}

// noSettingsError is start's (and scratch's) refusal without a terminal
// when p has no settings yet, instead of defaults: what to run first.
func noSettingsError(p *project.Project) error {
	if p.Dir == "" {
		// A scratch machine's questions are scratch's own.
		return fmt.Errorf("%s has no settings yet and there is no terminal to ask them; in a terminal: %s", p.Name, setupCommand(p))
	}
	return fmt.Errorf("%s has no settings yet: %s", p.Name, setupNeedsTerminal(p))
}

// outOfRange says that p's saved sizes are out of range on this host, as
// notes (settings.Fit) says, and that start uses them fitted.
func outOfRange(p *project.Project, notes []string) string {
	return fmt.Sprintf("%s's settings do not fit this host, start uses %s · %s saves them so", p.Name, strings.Join(notes, ", "), ui.Cyan("vmchamp setup"))
}

// runSetup asks the settings, proposing cur (nil: the defaults for this
// host), and saves them; the machine's name too, which sets p.Name, as
// long as p has no machine (a scratch machine: no settings either); then
// the name stays, rm resets it. It needs a terminal (ui.Interactive),
// but with pairs (KEY=VALUE, setPairs): those it sets on the proposal,
// without asking.
func runSetup(ctx context.Context, p *project.Project, cur *settings.Settings, pairs []string) (*settings.Settings, error) {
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
	if pairs != nil {
		s = settings.Proposal(propose, h)
		if name, err = setPairs(&s, h, pairs, name, fixed, taken); err != nil {
			return nil, err
		}
		p.Name = name
	} else if ui.Live() {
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
	confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
	var ns []savedName
	for _, c := range confs {
		// Only the name: settings that do not load (a backend not
		// here, say) still hold it.
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		n := savedName{path: c, owner: settingsOwner(c), name: settings.Peek(b, "name")}
		if n.name == "" {
			// As project.Find names it: after the directory, the key's start.
			key := strings.TrimSuffix(filepath.Base(c), project.SettingsExt)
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

const nameHelp = "the machine's name (ssh host NAME.vmchamp): lowercase letters, digits, - and _, at most 32"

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
		kv("sudo", onOff(false)+ui.Aside("root only from the host: ")+ui.Cyan("ssh "+runcfg.RootAlias(cmp.Or(s.Name, "NAME"))))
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
