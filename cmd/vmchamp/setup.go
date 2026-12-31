package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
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
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// setupOpts are setup's options.
type setupOpts struct {
	from, save, machine *string
	yes                 *bool
}

func setupFlags() (*flag.FlagSet, setupOpts) {
	fl := newFlags("setup")
	var o setupOpts
	o.from = fl.String("from", "", fromUsage)
	o.save = fl.String("save", "", "save the settings and rules of the project as the template `NAME`")
	o.yes = fl.Bool("yes", false, "do not ask: save without the form")
	fl.BoolVar(o.yes, "y", false, "")
	o.machine = machineFlag(fl)
	return fl, o
}

// setup asks the project's settings again, proposing the saved ones, or
// with --from a template's; KEY=VALUE pairs set those keys without asking,
// --yes saves what the form would propose. --save makes a template instead.
func setup(ctx context.Context, args []string) error {
	fl, opts := setupFlags()
	machine := opts.machine
	checkFromValue("setup", args)
	rest, pairs := splitPairs(parseInterspersed(fl, args))
	if len(rest) > 0 {
		oldMachineArg(ctx, "setup", rest[0], append(rest[1:], pairs...))
		commandError("setup", "unexpected arguments %q: settings go as KEY=VALUE", rest)
	}
	checkPairs("setup", pairs)
	saving := false
	fl.Visit(func(f *flag.Flag) { saving = saving || f.Name == "save" })
	if saving && (*opts.from != "" || pairs != nil) {
		commandError("setup", "--save saves the settings as they are: without --from and KEY=VALUE")
	}
	from, err := loadFrom("setup", *opts.from)
	if err != nil {
		return err
	}
	if from != nil {
		if mode, ok := untilStopPair(pairs); ok {
			commandError("setup", "network=%s%s is for a running machine, it does not go with --from", mode, settings.UntilStopSuffix)
		}
	}
	if *opts.yes && pairs == nil {
		pairs = []string{} // what the form would propose, as it is
	}
	p, err := targetOf(ctx, *machine, targetOpts{rename: pairValue(pairs, "name")})
	if err != nil {
		return err
	}
	engine.SetLockOwner("setup " + p.Name)
	if saving {
		if err := checkPlace(ctx, p); err != nil {
			return err
		}
		return saveTemplate(ctx, p, *opts.save, *opts.yes)
	}
	if pairs == nil && !canForm() {
		return errors.New(setupNeedsTerminal(p, from))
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
	if mode, ok := onlyNetworkPair(pairs); ok && cur != nil && from == nil {
		if until, ok := settings.ParseUntilStop(mode); ok {
			// The running machine alone, until it stops; the setting stays.
			return networkUntilStop(ctx, termOut(), p, until)
		}
		// A running machine switches live where it can.
		return switchNetwork(ctx, termOut(), p, mode)
	}
	if cur != nil {
		fitted := *cur
		if notes := fitted.Fit(settings.DetectHost()); len(notes) > 0 {
			ui.Warn(os.Stdout, "the saved settings do not fit this host: %s", strings.Join(notes, ", "))
		}
	}
	noMachines := !engine.CanQEMU() && !engine.HasEngine()
	// The form's buttons offer what setupOffer would (a restart only
	// for what a live switch cannot do); the machine is looked up once.
	var found struct {
		m    *engine.Machine
		err  error
		done bool
	}
	find := func() (*engine.Machine, error) {
		if !found.done {
			found.m, found.err = ownVM(ctx, p, io.Discard)
			found.done = true
		}
		return found.m, found.err
	}
	formOffer := func(s *settings.Settings) (offer, string) {
		diff := func(m *engine.Machine) ([]string, resize) {
			why, rs, err := machineDiff(p, s, m)
			if err != nil {
				return nil, resize{}
			}
			return why, rs.restarts(m)
		}
		o, m, _ := setupOffer(cur, s, noMachines, find, diff)
		if o == offerRestart {
			_, rs := diff(m)
			return o, rs.String()
		}
		return o, ""
	}
	s, choice, err := runSetup(ctx, p, cur, from, pairs, formOffer)
	if err != nil {
		return err
	}
	// Not saved: applied below, to the running machine alone.
	untilStop := s.NetworkUntilStop
	s.NetworkUntilStop = ""
	if cur != nil && !cur.Clone && s.Clone && p.Dir != "" {
		// Until now the machine could write .git: what is new there may be its.
		gitCheck(ctx, os.Stderr, p, true)
	}
	if b, err := engine.BackendNamed(s.Backend); err == nil {
		if pf, ok := b.(engine.Preflighter); ok {
			// Before offering a start (and its build).
			if err := pf.Preflight(ctx); err != nil {
				return fmt.Errorf("settings saved, but %w", err)
			}
		}
	}
	// An existing rules file lacks the new features' suggestions.
	for _, l := range featureRulesInfo(p, addedFeatures(cur, s)) {
		fmt.Println(l)
	}
	// The machine is on another engine: ask now, start would not find it there.
	// With KEY=VALUE nothing is asked; start asks instead.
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
			// Already confirmed: start recreates it on the new engine.
			return startArgs(ctx, projectArgs(p), true)
		}
	}
	if !noMachines {
		applied, err := setupNetworkNow(ctx, termOut(), p, s)
		if err != nil {
			return err
		}
		if applied && onlyNetwork(cur, s) && untilStop == "" {
			if pairs != nil { // the form's save said so already
				fmt.Printf("%s  settings saved\n", ui.Bold(p.Name))
			}
			return nil
		}
	}
	if untilStop != "" {
		if err := networkUntilStop(ctx, termOut(), p, untilStop); err != nil {
			return err
		}
		if onlyNetwork(cur, s) {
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
	defer setupLogins(ctx, os.Stdout, p, cur, s)()
	switch o {
	case offerRestart:
		ok, err := acceptOffer(o, choice, func() (bool, error) {
			_, rs := diff(m)
			q := fmt.Sprintf("%s runs. Restart it now for %s? What runs in it stops; its files all stay", p.Name, rs)
			return ui.Confirm(ctx, stdin, os.Stdout, q, false)
		})
		if err != nil {
			return err
		}
		if ok {
			if err := stop(ctx, projectArgs(p)); err != nil {
				return err
			}
			return startArgs(ctx, projectArgs(p), false)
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
			if err := stop(ctx, projectArgs(p)); err != nil {
				return err
			}
			// Already confirmed: start must not ask again.
			return startArgs(ctx, projectArgs(p), true)
		}
	case offerStart:
		ok, err := acceptOffer(o, choice, func() (bool, error) {
			q := fmt.Sprintf("%s has no machine yet. Start it now?", p.Name)
			if m != nil {
				q = fmt.Sprintf("%s is stopped. Start it now?", p.Name)
			}
			return ui.Confirm(ctx, stdin, os.Stdout, q, true)
		})
		if err != nil {
			return err
		}
		if ok {
			return startArgs(ctx, projectArgs(p), false)
		}
	}
	var why []string
	var rs resize
	if m != nil {
		why, rs = diff(m)
	}
	if m != nil && m.Running() && onlyDevices(cur, s) && len(why) == 0 && !rs.restarts(m).any() {
		// The bridge plugs them in and out (watchDevices).
		saved := ""
		if pairs != nil {
			saved = "settings saved " + ui.Dim("·") + " "
		}
		if _, rootless := m.Labels[engine.USBNodesLabel]; rootless {
			fmt.Printf("%s  %s%s applies them%s\n", ui.Bold(p.Name), saved, ui.Cyan("vmchamp stop"+hereOpt(p)+" && vmchamp start --recreate"+hereOpt(p)), ui.Aside("a rootless engine gives devices only to a new machine"))
			return nil
		}
		fmt.Printf("%s  %sthe running machine takes the devices now%s %s %s\n", ui.Bold(p.Name), saved, unpickNote(m, cur, s), ui.Dim("·"), ui.Cyan("vmchamp status"+hereOpt(p)))
		return nil
	}
	if pairs == nil { // the form's save said "settings saved" already
		fmt.Printf("%s  %s applies the settings\n", ui.Bold(p.Name), ui.Cyan(appliesBy(m, why, rs, hereOpt(p))))
		return nil
	}
	fmt.Printf("%s  settings saved %s %s applies them\n", ui.Bold(p.Name), ui.Dim("·"), ui.Cyan(appliesBy(m, why, rs, hereOpt(p))))
	return nil
}

// setupNetworkNow switches p's running machine to the network mode of s
// live where it can, else says the next start applies it. applied: it
// switched now.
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
		// The wider mode must not stay in force until the stop.
		if err := endUntilStop(ctx, o, p, s, m); err != nil {
			return false, err
		}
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
		// No longer live-switchable (resize.notLive): start reports it.
		applied = rs.Network == ""
		return applied, nil
	})
	return applied, err
}

// onlyNetwork tells whether s differs from cur only in the network mode
// (ignoring host-given timezone and locale): then a live switch left
// nothing for a start to apply.
// onlyDevices tells whether s differs from cur in the setting devices
// alone (beside what is always the host's).
// unpickNote is the aside for a running container machine when s
// drops a device cur had: a device its programs opened already stays
// open until the machine stops (removing the node does not close it).
func unpickNote(m *engine.Machine, cur, s *settings.Settings) string {
	if m == nil || m.Backend != engine.BackendContainer || cur == nil || s == nil {
		return ""
	}
	for _, c := range cur.DeviceSpecs() {
		if !slices.Contains(s.DeviceSpecs(), c) {
			return ui.Aside("a device the machine has open stays usable there until it stops")
		}
	}
	return ""
}

func onlyDevices(cur, s *settings.Settings) bool {
	if cur == nil || s == nil || cur.Devices == s.Devices {
		return false
	}
	c := *cur
	c.Devices, c.Timezone, c.Locale, c.Template = s.Devices, s.Timezone, s.Locale, s.Template
	if s.Backend == engine.BackendContainer {
		c.CPUs, c.MemMiB, c.DiskGiB = s.CPUs, s.MemMiB, s.DiskGiB // a container has no sizes
	}
	return c.Equal(*s)
}

func onlyNetwork(cur, s *settings.Settings) bool {
	if cur == nil || s == nil {
		return false
	}
	c := *cur
	c.Network, c.Timezone, c.Locale, c.Template = s.Network, s.Timezone, s.Locale, s.Template
	return c.Equal(*s)
}

// liveChange runs change on p's running machine under its lock (nothing if
// a start or stop got there first) and, if it changed something, reruns
// Setup in it so vmchamp-info and the prompt show the current network mode.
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
	// As start: netd rereads the rules after the switch (also to filtered).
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

// formChoice is what the setup form's button pressed asks for besides
// saving.
type formChoice int

const (
	choiceAsk     formChoice = iota // no form: setup asks what it offers
	choiceSave                      // Save: nothing more
	choiceStart                     // Save and start
	choiceRestart                   // Save and restart
)

// offerButtons are the setup form's buttons for offer o, and what each
// asks for; what (offerRestart) is what a restart changes, "cpus 2 → 4".
// A recreate gets no button: setup asks after saving, naming what is
// lost.
func offerButtons(o offer, what string) ([]ui.Button, []formChoice) {
	save := ui.Button{Label: "Save", Does: "saves"}
	switch o {
	case offerStart:
		return []ui.Button{{Label: "Save and start", Does: "saves and starts it", First: true}, save},
			[]formChoice{choiceStart, choiceSave}
	case offerRestart:
		does := "saves and restarts it"
		if what != "" {
			does += " for " + what
		}
		save.First = true // a restart stops what runs: not by Enter after Enter
		return []ui.Button{{Label: "Save and restart", Does: does + "; what runs in it stops"}, save},
			[]formChoice{choiceRestart, choiceSave}
	}
	return []ui.Button{save}, []formChoice{choiceSave}
}

// acceptOffer tells whether setup does what it offers (o): the form's
// button answered for a start or a restart (c); without the form
// (choiceAsk), and for what has no button, ask asks.
func acceptOffer(o offer, c formChoice, ask func() (bool, error)) (bool, error) {
	switch {
	case c == choiceAsk:
		return ask()
	case o == offerStart:
		return c == choiceStart, nil
	case o == offerRestart:
		return c == choiceRestart, nil
	}
	return ask()
}

// setupOffer picks what setup offers after saving s (cur: the settings
// before, nil if none): start if there is no machine or it is stopped; recreate a running
// one whose Linux, backend or sudo changed, since start never replaces a
// running machine; restart a running one that only has new sizes. A find
// error is returned only when a recreate would be asked; otherwise start
// reports it.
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
	case !m.Running():
		return offerStart, m, nil // start applies what changed (asking where it replaces the machine)
	case m.Running() && changed:
		return offerRecreate, m, nil
	case m.Running():
		if why, rs := diff(m); len(why) == 0 && rs.any() {
			return offerRestart, m, nil
		}
	}
	return offerNone, m, nil
}

// ensureSettings returns the project's settings. If there are none yet,
// start's KEY=VALUE (startPairs) and --yes set them on the proposal, else
// the setup form asks them; without a form that fails, naming both ways.
// KEY=VALUE for saved settings is an error naming setup.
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
		if startPairs != nil || startFrom != nil {
			return nil, settingsSavedError(p, startFrom, startPairs)
		}
		h := settings.DetectHost()
		if notes := s.Fit(h); len(notes) > 0 {
			ui.Warn(os.Stderr, "%s", outOfRange(p, notes))
		}
		s.TakeHost(h)
		return s, nil
	}
	if startPairs != nil || startYes {
		if mode, ok := untilStopPair(startPairs); ok {
			// Not saved, and the new machine does not run yet.
			return nil, fmt.Errorf("network=%s%s is for a running machine; a new one: network=%s", mode, settings.UntilStopSuffix, mode)
		}
		pairs := startPairs
		if pairs == nil {
			pairs = []string{} // the proposal as it is
		}
		s, _, err := runSetup(ctx, p, nil, startFrom, pairs, nil)
		if err != nil {
			return nil, err
		}
		home, _ := os.UserHomeDir()
		fmt.Printf("%s  settings saved %s\n", ui.Bold(p.Name), ui.Dim(tildeHome(path, home)))
		return s, nil
	}
	if !canForm() {
		// No silent defaults: backend, network, ... are the user's choice.
		return nil, noSettingsError(p)
	}
	return startAfterSetup(runSetup(ctx, p, nil, startFrom, nil, firstSetupOffer))
}

// settingsSavedError is start's (scratch's) error for KEY=VALUE or --from
// when p has settings already: setup changes them.
func settingsSavedError(p *project.Project, from *settings.Template, pairs []string) error {
	line, what := "vmchamp setup"+hereOpt(p), "KEY=VALUE sets"
	if from != nil {
		line, what = line+" --from "+from.Name, "--from sets"
	}
	for _, a := range pairs {
		if !restWord.MatchString(a) {
			a = shellWord(a)
		}
		line += " " + a
	}
	return fmt.Errorf("%s has settings already, %s only those of a new machine: %s changes them", p.Name, what, ui.Cyan(line))
}

// firstSetupOffer is the offer of the first setup from start or scratch:
// the form's buttons are Save and start or Save.
func firstSetupOffer(*settings.Settings) (offer, string) { return offerStart, "" }

// startAfterSetup is what start goes on with after the first setup (s,
// pressed c, err): s, unless Save (not Save and start) ended it there
// (errSavedOnly); without the form (choiceAsk) start goes on.
func startAfterSetup(s *settings.Settings, c formChoice, err error) (*settings.Settings, error) {
	if err == nil && c == choiceSave {
		return nil, errSavedOnly
	}
	return s, err
}

// errSavedOnly ends start (and scratch) with exit code 0: the first setup
// was saved with Save, not Save and start.
var errSavedOnly = errors.New("saved, not started")

// canForm tells whether setup can show its form: a terminal to answer
// and one that redraws (ui.Live; not TERM=dumb). Without it settings come
// as KEY=VALUE.
func canForm() bool { return canAsk() && ui.Live() }

// setupNeedsTerminal is setup's error without the form: settings then
// come as KEY=VALUE, a template's (from) with --yes.
func setupNeedsTerminal(p *project.Project, from *settings.Template) string {
	cmd := "vmchamp setup"
	if otherProject(p) != "" {
		cmd += machineOpt(p.Dir)
	}
	if from != nil {
		return "the setup form needs a terminal, or take the template as it is: " + cmd + " --from " + from.Name + " --yes"
	}
	return "the setup form needs a terminal, or give settings: " + cmd + " KEY=VALUE…"
}

// noSettingsError is start's (and scratch's) error without the form when
// p has no settings yet: -y takes the proposal, KEY=VALUE sets keys.
func noSettingsError(p *project.Project) error {
	line := "vmchamp start" + hereOpt(p)
	if p.Dir == "" {
		line = "vmchamp scratch" + machineOpt(p.Name)
	}
	if startFrom != nil {
		line += " --from " + startFrom.Name
	}
	fix := line + " -d -y"
	if runArgv != nil {
		fix = line + " -y -- " + shownCommand(runArgv)
	}
	return fmt.Errorf("%s has no settings yet and no terminal to ask them: %s, or KEY=VALUE (%s lists them)",
		p.Name, ui.Cyan(fix), ui.Cyan("vmchamp setup --help"))
}

// outOfRange warns that p's saved sizes do not fit this host and start
// uses the fitted ones (notes from settings.Fit).
func outOfRange(p *project.Project, notes []string) string {
	return fmt.Sprintf("%s's settings do not fit this host, start uses %s · %s saves the sizes that fit", p.Name, strings.Join(notes, ", "), ui.Cyan("vmchamp setup"))
}

// runSetup asks the settings, proposing cur (nil: host defaults), and
// saves them. It also asks the name (sets p.Name) unless nameFixed. pairs
// (KEY=VALUE) are set on the proposal without asking; otherwise it needs
// a terminal. The template from, if any, is applied to the proposal first,
// and its rules added once the settings are saved.
func runSetup(ctx context.Context, p *project.Project, cur *settings.Settings, from *settings.Template, pairs []string, formOffer func(*settings.Settings) (offer, string)) (*settings.Settings, formChoice, error) {
	choice := choiceAsk
	h := settings.DetectHost()
	h.Git = isGitRepo(p.Dir)
	h.LoginWarns = authLogins()
	propose := settings.Defaults(h)
	if cur != nil {
		propose = *cur
	} else if p.Dir == "" {
		// A scratch machine is short-lived: propose the smallest preset.
		small := settings.Presets(h)[0]
		propose.CPUs, propose.MemMiB = small.CPUs, small.MemMiB
	}
	s := propose
	ms, err, cerr := installedMachines(ctx)
	if err != nil {
		return nil, choiceAsk, err
	}
	if cerr == nil {
		// The engine's caps decide what fits a container there and the sudo help.
		h.SetEngineCaps(ctx)
	}
	if !engine.BuildInVM() {
		// Also without any engine socket: an installed but stopped engine
		// is still a (grey) choice, "docker not running".
		// Propose the recorded engine, else the machine's or the current one.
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
	s = settings.Proposal(propose, h)
	says := "" // what the template does, for before the save
	if from != nil {
		before := s
		if s, err = fromTemplate(from, s, h, pairs); err != nil {
			return nil, choiceAsk, err
		}
		keeps, err := keepsRules(p, from)
		if err != nil {
			return nil, choiceAsk, err
		}
		s.Template = from.Name
		says = "from template " + from.Name + ui.Aside(templateSays(from, s.Network))
		if keeps {
			says += " not added"
		}
		if cur != nil {
			ks := settings.TemplateChanges(from, &before, &s)
			says += ui.Aside("changes " + cmp.Or(strings.Join(ks, ", "), "nothing"))
		}
	}
	if pairs != nil {
		if name, err = setPairs(&s, h, pairs, name, fixed, taken); err != nil {
			return nil, choiceAsk, err
		}
		if says != "" {
			fmt.Printf("%s  %s\n", ui.Bold(name), says)
		}
		p.Name = name
	} else {
		if !canForm() {
			return nil, choiceAsk, errors.New(setupNeedsTerminal(p, from)) // the callers check it first
		}
		h.Running = setupRunning(ctx, p, cur != nil)
		// The buttons follow the rows: a new size may make a restart.
		var choices []formChoice
		buttons := func() []ui.Button {
			o, what := offerNone, ""
			if formOffer != nil {
				o, what = formOffer(&s)
			}
			var bs []ui.Button
			bs, choices = offerButtons(o, what)
			return bs
		}
		var pressed int
		if name, pressed, err = setupForm(ctx, &s, h, p, name, fixed, taken, cur != nil, says, buttons); err != nil {
			return nil, choiceAsk, err
		}
		choice = choices[min(pressed, len(choices)-1)]
		p.Name = name
	}
	s.Name = p.Name
	path, err := p.SettingsFile()
	if err != nil {
		return nil, choiceAsk, err
	}
	where := settingsWhere(p)
	// Only container backends keep an engine; if none answered, recordEngine or start sets it.
	if !s.OnEngine() {
		s.Engine, s.EngineHost = "", ""
	}
	if !h.Git {
		s.Clone = false // the form locks it
	}
	if err := s.SaveMisfit(h); err != nil {
		return nil, choiceAsk, err // the form and KEY=VALUE refuse it already
	}
	if err := s.Save(path, where); err != nil {
		return nil, choiceAsk, err
	}
	if from != nil {
		// Before anything runs on the settings: filtered without its rules
		// opens nothing.
		if err := addTemplateRules(p, from); err != nil {
			return nil, choiceAsk, fmt.Errorf("settings saved, but not the rules of template %s: %w", from.Name, err)
		}
	}
	if err := recordEngine(ctx, p, &s, path, where); err != nil {
		return nil, choiceAsk, err
	}
	if pairs == nil {
		// Before any question that follows: saying no there keeps them.
		home, _ := os.UserHomeDir()
		fmt.Printf("%s  settings saved %s\n", ui.Bold(p.Name), ui.Dim(tildeHome(path, home)))
	}
	if err := addDevices(ctx, &s, h, pairs == nil, func() bool { return runsWithoutUSB(ctx, p) }); err != nil {
		return nil, choiceAsk, err
	}
	unusedHint(cur, func() []usb.Device { return h.USB })
	return &s, choice, nil
}

// settingsWhere names p in its settings file's comment (settings.Format).
func settingsWhere(p *project.Project) string {
	if p.Dir == "" {
		return "the scratch machine " + p.Name
	}
	return p.Dir
}

// setupRunning tells whether p's machine runs, for saved settings: then
// the form offers the modes until stop.
func setupRunning(ctx context.Context, p *project.Project, saved bool) bool {
	if !saved {
		return false
	}
	m, err := ownVM(ctx, p, io.Discard)
	return err == nil && m != nil && m.Running()
}

// nameFixed tells whether setup must keep p's name: while p has a machine,
// and for a scratch machine once saved, since its files are named after it.
func nameFixed(p *project.Project, saved bool, ms []engine.Machine) bool {
	return saved && p.Dir == "" || slices.ContainsFunc(ms, func(m engine.Machine) bool { return m.Name == p.VM() && takenBy(p, &m) == "" })
}

const fixedNote = "fixed while there is a machine: vmchamp rm first to rename it"

// nameTaken returns a func naming who else has a machine or saved
// settings under a name, "" if nobody.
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
			// A scratch p has no machine yet (runSetup): one of that name is another's.
			return owner(&ms[i])
		}
		return takenBy(&q, &ms[i])
	}
}

// savedName is the machine name a settings file saves, and its owner
// (project directory or "scratch").
type savedName struct{ path, name, owner string }

// ofProject tells whether n is the settings of the project directory it names.
func (n savedName) ofProject() bool {
	return filepath.IsAbs(n.owner) && project.At(n.owner).Key() == strings.TrimSuffix(filepath.Base(n.path), project.SettingsExt)
}

func savedNames() []savedName {
	dir, err := project.SettingsDir()
	if err != nil {
		return nil
	}
	confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
	var ns []savedName
	for _, c := range confs {
		// Peek only the name: settings that fail to load still hold it.
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		n := savedName{path: c, owner: settingsOwner(c), name: settings.Peek(b, "name")}
		if n.name == "" {
			// Fall back to the key's start, as project.Find names it.
			key := strings.TrimSuffix(filepath.Base(c), project.SettingsExt)
			n.name = key[:max(strings.LastIndexByte(key, '-'), 0)]
		}
		ns = append(ns, n)
	}
	return ns
}

// savedBy names the owner of other saved settings using p.Name, "" if none.
func savedBy(p *project.Project, saved []savedName) string {
	own, _ := p.SettingsFile()
	for _, n := range saved {
		if n.name == p.Name && n.path != own {
			return n.owner
		}
	}
	return ""
}

// settingsOwner reads the project directory from a settings file's first
// line (settings.Format), "scratch" for a scratch machine.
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

func freeName(name string, taken func(string) string) string {
	def := name
	for i := 2; taken(def) != ""; i++ {
		suffix := fmt.Sprintf("-%d", i)
		def = strings.TrimRight(name[:min(len(name), 32-len(suffix))], "-") + suffix
	}
	return def
}

func checkName(a string, taken func(string) string) error {
	if !project.ValidName(a) {
		return fmt.Errorf("%q is not a name", a)
	}
	if who := taken(a); who != "" {
		return fmt.Errorf("%s is taken by %s, pick another name", a, who)
	}
	return nil
}

// setupForm is the terminal setup dialog: name and settings as one
// ui.Form with buttons, and p's custom setup's row last; pressed is the
// button's index. edit: s was saved before; about: more for the title.
func setupForm(ctx context.Context, s *settings.Settings, h settings.Host, p *project.Project, name string, fixed bool, taken func(string) string, edit bool, about string, buttons func() []ui.Button) (_ string, pressed int, _ error) {
	title := "proposed settings"
	if edit {
		title = "settings"
	}
	if about != "" {
		title += " " + ui.Plain(about)
	}
	row := ui.Row{Label: "name", Value: func() string { return name }}
	if fixed {
		row.Note = func() string { return "fixed while the machine exists" }
	} else {
		row.TypeHelp = "a-z, 0-9, - and _, at most 32: also its ssh host " + thisSetup().Alias("NAME")
		row.Set = func(a string) error {
			if err := checkName(a, taken); err != nil {
				return err
			}
			name = a
			return nil
		}
	}
	rows := append([]ui.Row{row}, settings.Rows(s, h)...)
	// Last: the custom setup, a file of its own (saved when the editor
	// closes, not with the settings).
	rows = append(rows, customRow(ctx, p))
	pressed, err := ui.Form(ctx, stdin, os.Stdout, title, rows, buttons)
	if errors.Is(err, ui.ErrCancelled) {
		// Quietly: cancelling is no error; main exits 130 as on Ctrl+C.
		fmt.Println(ui.Dim("cancelled, nothing saved"))
	}
	return name, pressed, err
}

type kvPair struct{ key, value string }

// settingsLines are s as KV lines in setup's order; all also includes
// unset and off ones.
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
		e := cmp.Or(s.Engine, "engine")
		if p := engine.Product(s.EngineHost); p != "" {
			e += " in " + p
		}
		kv("engine", e+ui.Aside(s.EngineHost))
	}
	kv("linux", s.Linux().Title)
	if s.Emulated() {
		kv("arch", s.MachineArch()+ui.Aside("emulated, "+settings.EmulatedSlower))
	}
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
	kv("clipboard", s.Clipboard.String())
	kv("notify", map[bool]string{true: "no", false: "yes"}[s.NoNotify])
	if s.NoSudo {
		kv("sudo", onOff(false)+ui.Aside("root only from the host: ")+ui.Cyan("ssh "+thisSetup().RootAlias(cmp.Or(s.Name, "NAME"))))
	} else {
		kv("sudo", onOff(true))
	}
	if sz.Has(engine.SizeNested) {
		kv("nested", onOff(s.Nested))
	}
	if sz.Has(engine.SizeBalloon) {
		kv("balloon", onOff(s.Balloon))
	}
	if s.GPU != "" {
		mem := "GPU memory up to " + settings.FormatMem(engine.GPUMemMiB(s.GPUMemMiB))
		if s.GPUMemMiB == 0 {
			mem += ", a quarter of the host's"
		}
		kv("gpu", s.GPU+ui.Aside(mem))
	} else if all && engine.CapsOf(s.Backend).Kind == engine.KindVM {
		kv("gpu", engine.GPUOff)
	}
	network := ui.Mode(s.Network, ui.Color())
	if gnet.Valid() && gnet != netd.Default {
		// Not the default subnet (the host itself is on netd.Default's).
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
	if len(s.Auth) > 0 || all {
		kv("logins", loginsText(s))
	}
	if s.Template != "" {
		kv("template", s.Template+ui.Aside("the settings started from it, they may differ"))
	} else if all {
		kv("template", ui.Dim("-"))
	}
	return ls
}

// loginsText is the setting auth for settingsLines: the tools, or none,
// and after it the warning of one without a login on the host.
func loginsText(s *settings.Settings) string {
	if len(s.Auth) == 0 {
		return "none"
	}
	v := strings.Join(s.Auth, " ")
	ws := authLogins()
	var warns []string
	for _, t := range s.Auth {
		if w := ws[t]; w != "" {
			warns = append(warns, w)
		}
	}
	if len(warns) > 0 {
		return v + " " + ui.Dim("·") + " " + ui.Yellow(strings.Join(warns, " · "))
	}
	return v
}
