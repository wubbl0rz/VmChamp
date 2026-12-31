package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func statusFlags() (fl *flag.FlagSet, verbose, sshConf *bool) {
	fl = newFlags("status")
	sshConf = fl.Bool("ssh-config", false, "print the ssh config entry of the running machine")
	verbose = fl.Bool("verbose", false, "also show empty settings and where the files are")
	return fl, verbose, sshConf
}

// Timeouts for status's background parts (goAt); a slower one is left out.
const (
	usageTimeout = 3 * time.Second  // a running machine's CPU and memory (Stats)
	quickTimeout = 2 * time.Second  // netd's mode until stop, the rules' state, .git's news
	hostTimeout  = 5 * time.Second  // check.ForProject
	probeTimeout = 12 * time.Second // the isolation probe in the machine (statusTimeout each)
)

// statusSections are the host checks relevant to the project's machine
// (vmchamp self status runs all of check.Sections). A var for tests.
var statusSections = []func(*check.Env) check.Section{check.ForProject}

// status shows the project's machine, its settings and what runs for it,
// then the problems found with hints. Read-only; slow parts run in
// parallel with timeouts. Exits 1 on a failure vmchamp cannot work with.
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
	// One spinner for all of it, then the report in one piece.
	var sp *ui.Spinner
	if ui.Live() {
		sp = ui.NewSpinner(os.Stdout)
		defer sp.Stop()
		sp.Set("reading the machine")
	}
	r := &statusReport{ctx: ctx, p: p, home: home, s: s, verbose: *verbose}
	if err := r.gather(); err != nil {
		return err
	}
	var out bytes.Buffer
	r.header(&out)
	r.facts(&out)
	sections := r.sections()
	if sp != nil {
		sp.Stop()
	}
	os.Stdout.Write(out.Bytes())
	fails, _ := check.Render(os.Stdout, sections, *verbose)
	if r.empty() {
		r.emptyHint(os.Stdout, len(check.Problems(sections, *verbose)) == 0)
	}
	if fails > 0 {
		os.Exit(1)
	}
	return nil
}

// statusReport is what status gathers and shows about a project.
type statusReport struct {
	ctx     context.Context
	p       *project.Project
	home    string
	s       *settings.Settings // nil: none yet
	verbose bool
	target  string // " name" when p is not the current directory's

	m          *engine.Machine // nil: none, or its engine is down
	machineErr error           // statusMachine's, its engine down
	downEP     engine.Endpoint
	engineDown bool
	running    bool

	git, usage, untilStop *pending[string]
	disk                  *pending[statusDisk]
	host                  *pending[[]check.Section]
	netRes                *pending[netReport]
	netTitle              string // "rules" or "isolation"

	ref   string
	why   []string
	rs    resize
	unfit []string // settings.Fit's notes
	lines []kvPair

	image, note string
	stateHint   check.Item
	netItems    []check.Item
}

// netReport is status's rules or isolation line and its section's items.
type netReport struct {
	line  string
	items []check.Item
}

// gather finds p's machine, starts the background checks and compares it
// with the settings. An engine that does not answer is not an error: the
// machine is shown as unknown.
func (r *statusReport) gather() error {
	ctx, p, s := r.ctx, r.p, r.s
	if s != nil && p.Dir != "" && !s.Clone {
		// As start and stop warn of it, but without saving the record:
		// status writes nothing.
		r.git = goAt(quickTimeout, func() string { return gitPending(ctx, p) })
	}
	_, _, m, err := statusMachine(ctx, p, s)
	r.downEP, r.engineDown = engine.DownEndpoint(err)
	if err != nil && !r.engineDown {
		return err
	}
	r.m, r.machineErr = m, err
	r.running = m != nil && m.Running()
	if otherProject(p) != "" {
		r.target = projectOpt(p)
	}
	r.goChecks()
	r.compare()
	return nil
}

// goChecks starts the background checks that need the machine.
func (r *statusReport) goChecks() {
	ctx, p, m := r.ctx, r.p, r.m
	e := &check.Env{Ctx: ctx, Home: r.home, Project: p, Machine: m, Verbose: r.verbose}
	if r.s != nil {
		e.Backend = r.s.Backend
	}
	if m != nil {
		e.Backend = m.Backend
	}
	// A second more than the sections get: a late section says "skipped"
	// (runSection) instead of the host block vanishing without a word.
	r.host = goAt(hostTimeout+time.Second, func() []check.Section { return runSections(e, statusSections, hostTimeout) })
	if m != nil {
		home, _ := p.HomeDir()
		r.disk = goAt(usageTimeout, func() statusDisk { return diskOf(ctx, *m, home) })
	}
	if r.running {
		r.usage = goAt(usageTimeout, func() string { return usageText(ctx, m) })
		r.untilStop = goAt(quickTimeout, func() string {
			// A switch until the machine stops, as netd reports it.
			// network=<setting> ends it: live into the setting's mode, or,
			// where that applies only at the next start, back to the
			// machine's own.
			if now := untilStopNow(ctx, m); now != "" && r.s != nil {
				return untilStopText(now, r.s.Network, ui.Color()) + " " + ui.Dim("· "+setupCommand(p)+" network="+r.s.Network+" ends it")
			}
			return ""
		})
	}
	if m != nil && (r.running && m.Isolated() || m.Filtered()) {
		target := r.target
		if m.Filtered() {
			r.netTitle = "rules"
			r.netRes = goAt(quickTimeout, func() netReport {
				rr := readRules(p)
				rr.netd = netdFilesOf(ctx, m)
				line, items := rulesStatus(rr, target)
				return netReport{line, items}
			})
		} else {
			r.netTitle = "isolation"
			r.netRes = goAt(probeTimeout, func() netReport {
				line, items := isolationStatus(probeIsolation(ctx, p, m), target)
				return netReport{line, items}
			})
		}
	}
}

// compare fits the settings to the host as start does and compares them
// with the machine: outdated (why) or resized (rs).
func (r *statusReport) compare() {
	s, m := r.s, r.m
	if s == nil {
		return
	}
	h := settings.DetectHost()
	r.unfit = s.Fit(h) // as start takes them
	s.TakeHost(h)
	r.ref = baseRef(r.p, s)
	if m != nil {
		if w, rs, err := machineDiff(r.p, s, m); err == nil {
			r.why, r.rs = w, rs
		}
	}
	gnet := netd.Network{}
	if m != nil && m.Labels[engine.SettingLabel("network")] == s.Network {
		gnet = m.Net
	}
	r.lines = settingsLines(s, r.p, r.verbose, gnet)
}

// empty tells whether the project has neither settings nor a machine:
// status then shows only that, the hint and (verbose) the files there are.
func (r *statusReport) empty() bool {
	return r.s == nil && r.m == nil && !r.engineDown
}

// emptyHint is the one hint of an empty project, last; first a blank
// line when no problem above made one.
func (r *statusReport) emptyHint(w io.Writer, first bool) {
	if first {
		fmt.Fprintln(w)
	}
	ui.Hint(w, "%s, or %s", ui.Cyan("vmchamp setup"+r.target), ui.Cyan("vmchamp start"+r.target))
}

func (r *statusReport) setting(key string) string {
	for _, l := range r.lines {
		if l.key == key {
			return l.value
		}
	}
	return ""
}

func (r *statusReport) header(out io.Writer) {
	p, s, m := r.p, r.s, r.m
	var state string
	switch {
	case r.engineDown:
		state = ui.Yellow("unknown") + ui.Aside("engine "+r.downEP.Host+" does not answer")
	case r.empty():
		// The hint comes last (emptyHint).
		state = ui.Dim("no machine yet")
	case m == nil:
		state = ui.Dim("no machine")
		r.stateHint = check.Item{Label: "no machine yet", Hint: "vmchamp start" + r.target}
	case r.running:
		state = ui.Green("running")
	case m.Halted():
		state = ui.Yellow(m.State)
		// What halts it and what to run: the machines check says (check.Machines).
	default:
		state = ui.Yellow(m.State)
		r.stateHint = check.Item{Label: "the machine does not run", Hint: "vmchamp start" + r.target}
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
	switch {
	case m != nil && engine.Emulated(m.Labels[engine.ArchLabel]):
		about = append(about, engine.MachineArchOf(m)+" emulated")
	case m == nil && s != nil && s.Emulated():
		about = append(about, s.MachineArch()+" emulated")
	}
	built := ""
	var rec engine.Base
	if m != nil {
		built = m.Labels[builtLabel]
		_, rec, _ = machineBase(m, r.ref)
	} else if _, b, ok := engine.NewestBase(r.ref); r.ref != "" && ok {
		built, rec = b.Built, b
	}
	if built != "" {
		by := ""
		if m != nil {
			by = m.Labels[builtByLabel]
		}
		var age string
		age, r.image, r.note = imageAge(built, by, rec, time.Now(), newerBaseText(m, time.Now()))
		about = append(about, "image "+age)
		r.image += fromText(rec, r.verbose)
	}
	fmt.Fprintf(out, "%s  %s%s\n", ui.Bold(p.Name), state, ui.Aside(strings.Join(about, " · ")))
}

// facts writes the essentials, one per line; --verbose adds empty ones
// and the machine's and files' lines.
func (r *statusReport) facts(out io.Writer) {
	p, s, m := r.p, r.s, r.m
	if r.empty() {
		// No empty rows for "nothing here".
		if r.verbose {
			emptyPaths(r.ctx, out, p)
		}
		return
	}
	var kvs ui.KVList
	kv := func(key, v string) {
		if v == "" && !r.verbose {
			return
		}
		if v == "" {
			v = ui.Dim("-")
		}
		kvs.Add(key, "%s", v)
	}
	var disk statusDisk
	if r.disk != nil {
		disk, _ = r.disk.wait()
	}
	if s != nil {
		if c := engine.CapsOf(s.Backend); len(c.Sizes) == 0 {
			// No sizes: it takes what the host has.
			noun := c.Noun
			if p := engine.Product(s.EngineHost); s.OnEngine() && p != "" {
				noun += " in " + p
			}
			kv("machine", noun+ui.Aside(c.Aside))
		} else {
			what := fmt.Sprintf("%d %s · %s", s.CPUs, plural(s.CPUs, "cpu"), settings.FormatMem(s.MemMiB))
			if !disk.hasDisk || disk.disk.Size == 0 {
				// Else the disk line has its size.
				what += fmt.Sprintf(" · disk %d GiB", s.DiskGiB)
			}
			kv("machine", what)
		}
		network := r.setting("network")
		if r.untilStop != nil {
			if line, _ := r.untilStop.wait(); line != "" {
				network = line
			}
		}
		kv("network", network)
	}
	if r.netRes != nil {
		res, ok := r.netRes.wait()
		if !ok {
			res.line = ui.Dim("not checked · no answer in time")
		}
		r.netItems = res.items
		kv(r.netTitle, res.line)
	}
	// The Include written by start makes NAME.vmchamp an ssh host.
	login := ""
	if m != nil && m.HasSSH() {
		login = ui.Cyan(fmt.Sprintf("ssh %s@%s", userOf(p, m), thisSetup().Alias(p.Name)))
	}
	kv("ssh", login)
	fwds := ""
	if r.running {
		fwds = forwardsText(p)
	}
	kv("forwards", fwds)
	u := ""
	if r.usage != nil {
		u, _ = r.usage.wait()
	}
	kv("usage", u)
	kv("disk", disk.line())
	kv("kernel", kernelLine(engine.KernelOf(m), r.running, r.verbose))
	if s != nil {
		kv("features", r.setting("features"))
		kv("mounts", mountsLine(s))
		kv(hostMountKind, sshfsLine(p))
		if c := customState(p); c != "empty" || r.verbose {
			kv("custom", c)
		}
		kv("devices", devicesLine(p, s, r.running))
		for _, l := range r.lines {
			switch {
			case slices.Contains([]string{"backend", "linux", "arch", "cpus", "memory", "disk", "network", "features", "mounts", "devices"}, l.key):
				// In the header and the lines above.
			case r.verbose, l.key == "sudo" && s.NoSudo, l.key == "clone" && s.Clone, l.key == "logins", l.key == "template", l.key == "gpu" && s.GPU != "":
				kv(l.key, l.value)
			}
		}
	}
	if m != nil {
		for _, l := range containerStatusLines(m) {
			kv(l.key, l.value)
		}
	}
	if r.note != "" || r.verbose {
		kv("image", r.image)
	}
	if kvs.Len() > 0 {
		fmt.Fprintln(out)
		kvs.Write(out)
	}
	if m != nil && r.verbose {
		vmStatusLines(out, m)
	}
	if r.verbose {
		statusPaths(r.ctx, out, p, s, m, r.ref)
	}
}

// sections are the problems found, for check.Render.
func (r *statusReport) sections() []check.Section {
	p, s, m := r.p, r.s, r.m
	var sections []check.Section
	if len(r.unfit) > 0 {
		sections = append(sections, check.Section{Title: "settings", Items: []check.Item{{
			Status: check.Warn, Label: "sizes", Detail: "too big for this host, start uses " + strings.Join(r.unfit, ", "),
			Hint: "vmchamp setup · saves the sizes that fit",
		}}})
	}
	var newer *newerError
	switch {
	case errors.As(madeByNewer(p.Name, m), &newer):
		// Neither outdated nor resized: this vmchamp keeps it as it is.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Fail, Label: p.Name, Detail: newer.detail(), Hint: newer.hint(),
		}}})
	case len(r.why) > 0:
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Warn, Label: p.Name, Detail: "outdated (" + strings.Join(changedKeys(r.why, r.rs), ", ") + ")",
			Hint: appliesBy(m, r.why, r.rs, hereOpt(p)),
		}}})
	case r.rs.any():
		// The next start resizes it. A warning, since an Info shows only with --verbose.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Warn, Label: p.Name, Detail: r.rs.String() + " (" + appliedWhen(m, r.rs) + ")", Hint: appliesBy(m, r.why, r.rs, hereOpt(p)),
		}}})
	}
	if tools := authWaitsRestart(p, s, m); len(tools) > 0 {
		sections = append(sections, check.Section{Title: "auth", Items: []check.Item{{
			Status: check.Warn, Label: p.Name,
			Detail: "started by another vmchamp version: it gets the login of " + strings.Join(tools, ", ") + " after a restart", Hint: restartCmd(hereOpt(p)),
		}}})
	}
	if items := kernelItems(engine.KernelOf(m)); items != nil {
		sections = append(sections, check.Section{Title: "machine", Items: items})
	}
	if len(r.netItems) > 0 {
		sections = append(sections, check.Section{Title: r.netTitle, Items: r.netItems})
	}
	if as := openAsks(p); len(as) > 0 {
		sections = append(sections, check.Section{Title: "network", Items: []check.Item{askItem(as, r.target)}})
	}
	if r.git != nil {
		if msg, _ := r.git.wait(); msg != "" {
			sections = append(sections, check.Section{Title: "git", Items: []check.Item{{
				Status: check.Warn, Label: ".git", Detail: msg, Hint: gitPendingHint(p),
			}}})
		}
	}
	if s != nil {
		if d := netPoolsDetail(s.FeatureNames(), netd.HostNetworks()); d != "" {
			sections = append(sections, check.Section{Title: "features", Items: []check.Item{{
				Status: check.Warn, Label: "networks", Detail: d, Hint: netPoolsHint,
			}}})
		}
	}
	if hs, ok := r.host.wait(); ok {
		sections = append(sections, hs...)
	} else if r.engineDown {
		// The host checks (which report it too) timed out: report it here.
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{{
			Status: check.Fail, Label: "engine", Detail: engine.Describe(r.downEP) + " does not answer (" + engine.DownReason(r.machineErr) + ")",
			Hint: check.DownHint(r.downEP, r.machineErr),
		}}})
	}
	if r.stateHint.Label != "" {
		r.stateHint.Show = true
		sections = append(sections, check.Section{Title: "machine", Items: []check.Item{r.stateHint}})
	}
	return sections
}

// usageText is the CPU and memory line of running m, "" if the backend does not say.
func usageText(ctx context.Context, m *engine.Machine) string {
	u, ok := engine.BackendOf(m).Stats(ctx, []string{m.Name})[m.Name]
	if !ok {
		return ""
	}
	if g := u.Guest; g != nil {
		// A vm: qemu's memory on the host, split into guest use and cache.
		return cpuText(u) + " cpu · " + memText(m, u, fmt.Sprintf(" on the host (guest %s + %s cache) of ", ui.Bytes(g.UsedBytes), ui.Bytes(g.CacheBytes))) + " memory"
	}
	return cpuText(u) + " cpu · " + memText(m, u, " of ") + " memory"
}

// imageAge returns the base's age for the header and the image line.
// note warns from two days before start offers a rebuild (baseMaxAge),
// or is newer when a newer base is ready.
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

// statusMachine finds p's machine (nil: none) among the installed ones.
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
	// Prefer the settings' backend if both backends have one of the name.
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

func cpuText(u engine.Usage) string { return fmt.Sprintf("%.0f%%", u.CPUPercent) }

// memText is "used<sep>limit": the engine's current limit (a container's
// follows the host each start), else the memory label it was made with.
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

// containerStatusLines are the userns and no_new_privs lines of a
// container machine; nothing for a vm machine, which has no labels.
func containerStatusLines(m *engine.Machine) []kvPair {
	var ls []kvPair
	switch m.Labels[engine.UserNSLabel] {
	case "true":
		ls = append(ls, kvPair{"userns", "yes" + ui.Aside("for rootless containers and browser sandboxes")})
	case "false":
		ls = append(ls, kvPair{"userns", "no" + ui.Aside("the features podman and chrome turn them on")})
	}
	if m.Labels[engine.NoNewPrivsLabel] == "true" {
		ls = append(ls, kvPair{"setuid", "off" + ui.Aside("setuid programs get no extra rights")})
	}
	return ls
}
