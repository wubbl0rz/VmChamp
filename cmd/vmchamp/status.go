package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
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
