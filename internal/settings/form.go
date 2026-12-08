package settings

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Rows are the rows of the setup form (ui.Form), on h: each changes s.
// Pass Proposal's settings, as Ask starts from. The form's own are those
// Ask asks: backend, engine (a container's), linux, version, size,
// network, sudo and features;
// the rest is in the Sub of the last row, advanced (advancedRow).
func Rows(s *Settings, h Host) []ui.Row {
	fs, ps := supportedFamilies(), Presets(h)
	fam := func() int {
		return slices.IndexFunc(fs, func(f family) bool {
			return slices.ContainsFunc(f.ds, func(d *plan.Distro) bool { return d.Name == s.Distro })
		})
	}
	preset := func() int {
		return slices.IndexFunc(ps, func(p Preset) bool { return p.CPUs == s.CPUs && p.MemMiB == s.MemMiB })
	}
	// Typed on either row: a Linux's name, or a family's for its first.
	setDistro := func(a string) error {
		if i := slices.IndexFunc(fs, func(f family) bool { return f.name == a }); i >= 0 {
			s.Distro = fs[i].ds[0].Name
			s.dropMisfitFeatures(h)
			return nil
		}
		d, err := distroNamed(a)
		if err == nil {
			s.Distro = d.Name
			s.dropMisfitFeatures(h)
		}
		return err
	}
	backend := ui.Row{
		Label: "backend", Value: func() string { return s.Backend },
		Help: backendHelp,
	}
	if bs := h.Backends(); len(bs) > 1 {
		backend.Move = func(d int) {
			s.Backend = bs[stop(slices.Index(bs, s.Backend), d, len(bs))]
			s.fixNetwork(h.Vsock)
			s.dropMisfitFeatures(h)
		}
		backend.Set = func(a string) error {
			b, err := parseBackend(h, a)
			if err == nil {
				s.Backend = b
				s.fixNetwork(h.Vsock)
				s.dropMisfitFeatures(h)
			}
			return err
		}
	} else if h.NoMachines() {
		backend.Note = func() string { return "this host can run no machines: no container engine, no VMs" + noVMsWhy(h) }
		backend.Help = "nothing can run a machine here: " + engine.NoMachinesHint
	} else {
		backend.Note = func() string { return "this host cannot run VMs" + noVMsWhy(h) }
		backend.Help = "a container of the host's engine: this host cannot run VMs" + noVMsWhy(h) + "; vmchamp self status says what to do"
	}
	rows := []ui.Row{
		backend,
		engineRow(s, h),
		{
			Label: "linux",
			Value: func() string {
				if i := fam(); i >= 0 {
					return fs[i].name
				}
				return s.Distro
			},
			Help: "the Linux the machine runs, its version below",
			// Another family starts at its first version.
			Move: func(d int) {
				s.Distro = fs[stop(fam(), d, len(fs))].ds[0].Name
				s.dropMisfitFeatures(h)
			},
			Set: setDistro,
		},
		{
			Label: "version", Value: func() string { return s.Linux().Title },
			Help: "the version of that Linux",
			Move: func(d int) {
				i := fam()
				if i < 0 {
					return
				}
				ds := fs[i].ds
				j := slices.IndexFunc(ds, func(x *plan.Distro) bool { return x.Name == s.Distro })
				s.Distro = ds[stop(j, d, len(ds))].Name
				s.dropMisfitFeatures(h)
			},
			Set: setDistro,
		},
		{
			Label: "size",
			Value: func() string {
				if i := preset(); i >= 0 {
					return ps[i].Name
				}
				return custom
			},
			Help: sizeHelp(ps),
			// From custom → is the next size with at least its cpus and
			// memory, ← the next with at most; none: it stays.
			Move: func(d int) {
				i := preset()
				switch {
				case i >= 0:
					i = stop(i, d, len(ps))
				case d < 0:
					for j, p := range ps { // the last one, the sizes grow
						if p.CPUs <= s.CPUs && p.MemMiB <= s.MemMiB {
							i = j
						}
					}
				default:
					i = slices.IndexFunc(ps, func(p Preset) bool { return p.CPUs >= s.CPUs && p.MemMiB >= s.MemMiB })
				}
				if i >= 0 {
					s.CPUs, s.MemMiB = ps[i].CPUs, ps[i].MemMiB
				}
			},
			Hidden: lacks(s, engine.SizeCPUs, engine.SizeMemory), // a container takes what the host has
		},
		{
			Label: "network", Value: func() string { return s.Network },
			Help: networkHelp,
			Note: func() string {
				return engine.ClosedNeeds(s.Backend, h.Vsock)
			},
			Move: func(d int) {
				ns := engine.CapsOf(s.Backend).Networks(h.Vsock)
				s.Network = ns[stop(slices.Index(ns, s.Network), d, len(ns))]
			},
			Set: func(a string) error {
				n, err := parseNetwork(s.Backend, h.Vsock, a)
				if err == nil {
					s.Network = n
				}
				return err
			},
		},
		{
			Label: "sudo", Value: func() string { return yesNo(!s.NoSudo) }, HelpFn: func() string { return SudoHelp(s.Backend, h.onEngineOf(s)) },
			Move: func(d int) {
				s.NoSudo = !toggle(!s.NoSudo, d)
				if s.NoSudo {
					s.dropGroupFeatures(h)
				}
			},
		},
	}
	return append(append(rows, featureRows(s, h)...), advancedRow(s, h))
}

// advancedRow is the form's row of what Ask does not ask: a Sub of
// advancedRows; its value names those that differ from the defaults
// (advancedChanges), "default" if none does.
func advancedRow(s *Settings, h Host) ui.Row {
	sub := advancedRows(s, h)
	return ui.Row{
		Label: "advanced",
		Value: func() string {
			cs := advancedChanges(s, h)
			if len(cs) == 0 {
				return "default"
			}
			return fmt.Sprintf("%d changed · %s", len(cs), strings.Join(cs, ", "))
		},
		HelpFn: func() string {
			var ls []string
			for _, r := range sub {
				if r.Hidden == nil || !r.Hidden() {
					ls = append(ls, r.Label)
				}
			}
			return "→ opens the rest: " + strings.Join(ls, ", ") + "; the value names those that differ from the defaults"
		},
		Sub: sub,
	}
}

// advancedRows are the rows of the form's advanced Sub: the size by
// hand, the disk, git, ssh_agent, nested, clone and clipboard; a vm's
// hidden on container.
func advancedRows(s *Settings, h Host) []ui.Row {
	rows := []ui.Row{
		{
			Label: "cpus", Value: func() string { return strconv.Itoa(s.CPUs) },
			Note: func() string { return fmt.Sprintf("host: %d", h.CPUs) },
			Help: cpusHelp(h),
			Move: func(d int) {
				s.CPUs = max(s.CPUs+cmp.Or(d, 1), 1)
				if h.CPUs > 0 {
					s.CPUs = min(s.CPUs, h.CPUs)
				}
			},
			Set:    setInt(&s.CPUs, cpusParser(h)),
			Hidden: lacks(s, engine.SizeCPUs),
		},
		{
			Label: "memory", Value: func() string { return FormatMem(s.MemMiB) },
			Note: func() string {
				if c := MemCap(h); c > 0 && s.MemMiB >= c {
					return fmt.Sprintf("max · host: %s, %s stay free", hostMem(h), FormatMem(hostReserveMiB))
				}
				return "host: " + hostMem(h)
			},
			Help: memHelp(h),
			Move: func(d int) {
				d = cmp.Or(d, 1)
				step := 1024 // GiB steps, below 2 GiB 256 MiB ones
				if s.MemMiB < 2048 || (d < 0 && s.MemMiB == 2048) {
					step = 256
				}
				m := max(next(s.MemMiB, step, d), minMemMiB)
				if c := MemCap(h); c > 0 {
					m = min(m, c)
				}
				s.MemMiB = m
			},
			Set:    setInt(&s.MemMiB, memParser(h)),
			Hidden: lacks(s, engine.SizeMemory),
		},
		{
			Label: "disk", Value: func() string { return strconv.Itoa(s.DiskGiB) + " GiB" },
			Help:   diskHelp,
			Move:   func(d int) { s.DiskGiB = min(max(next(s.DiskGiB, 5, cmp.Or(d, 1)), minDiskGiB), MaxDiskGiB) },
			Set:    setInt(&s.DiskGiB, parseDisk),
			Hidden: lacks(s, engine.SizeDisk),
		},
	}
	if h.GitName != "" && h.GitEmail != "" {
		rows = append(rows, ui.Row{
			Label: "git", Value: func() string { return yesNo(s.GitName != "") },
			Note: func() string {
				if s.GitName == "" {
					return ""
				}
				return fmt.Sprintf("%s <%s>", s.GitName, s.GitEmail)
			},
			Help: fmt.Sprintf("take over the git identity %s <%s>", h.GitName, h.GitEmail),
			Move: func(d int) {
				if toggle(s.GitName != "", d) {
					s.GitName, s.GitEmail = h.GitName, h.GitEmail
				} else {
					s.GitName, s.GitEmail = "", ""
				}
			},
		})
	}
	yesNoRow := func(label string, b *bool, help string) ui.Row {
		return ui.Row{Label: label, Value: func() string { return yesNo(*b) }, Help: help, Move: func(d int) { *b = toggle(*b, d) }}
	}
	// Without a git repo clone is locked, as off.
	clone := yesNoRow("clone", &s.Clone, cloneHelp)
	if !h.Git {
		clone.Locked = func() string { return noGitNote }
		clone.Help = noGitHelp
	}
	return append(rows,
		yesNoRow("ssh_agent", &s.SSHAgent, agentHelp),
		ui.Row{
			Label: "nested", Value: func() string { return yesNo(s.Nested) }, Help: nestedHelp, Hidden: lacks(s, engine.SizeNested),
			// Off takes out the features that need it (kvm).
			Move: func(d int) { s.Nested = toggle(s.Nested, d); s.dropMisfitFeatures(h) },
		},
		clone,
		ui.Row{
			Label: "clipboard", Value: func() string { return s.Clipboard.String() }, Help: clipboardHelp,
			Move: func(d int) {
				s.Clipboard = Clipboards[stop(slices.Index(Clipboards, s.Clipboard), d, len(Clipboards))]
			},
			Set: func(a string) error {
				c, err := ParseClipboard(strings.ToLower(strings.TrimSpace(a)))
				if err == nil {
					s.Clipboard = c
				}
				return err
			},
		})
}

// advancedChanges are the settings of the advanced Sub where s differs
// from the defaults (Defaults), as "nested yes": cpus and memory only
// for a size of no preset (custom), and only those that apply to s's
// backend.
func advancedChanges(s *Settings, h Host) []string {
	d := Defaults(h)
	var cs []string
	add := func(differs bool, label, value string) {
		if differs {
			cs = append(cs, label+" "+value)
		}
	}
	sz := s.Sizes()
	custom := !slices.ContainsFunc(Presets(h), func(p Preset) bool { return p.CPUs == s.CPUs && p.MemMiB == s.MemMiB })
	add(sz.Has(engine.SizeCPUs) && custom && s.CPUs != d.CPUs, "cpus", strconv.Itoa(s.CPUs))
	add(sz.Has(engine.SizeMemory) && custom && s.MemMiB != d.MemMiB, "memory", FormatMem(s.MemMiB))
	add(sz.Has(engine.SizeDisk) && s.DiskGiB != d.DiskGiB, "disk", strconv.Itoa(s.DiskGiB)+" GiB")
	if h.GitName != "" && h.GitEmail != "" {
		add((s.GitName != "") != (d.GitName != ""), "git", yesNo(s.GitName != ""))
	}
	add(s.SSHAgent != d.SSHAgent, "ssh_agent", yesNo(s.SSHAgent))
	add(sz.Has(engine.SizeNested) && s.Nested != d.Nested, "nested", yesNo(s.Nested))
	add(s.Clone != d.Clone, "clone", yesNo(s.Clone))
	add(s.Clipboard != d.Clipboard, "clipboard", s.Clipboard.String())
	return cs
}

// GroupsOf are the groups feature n of h puts the user in.
func (h Host) GroupsOf(n string) []string {
	for _, c := range h.Features {
		if c.Name == n {
			return c.Groups
		}
	}
	return nil
}

// RequiresOf is where feature n of h fits and what it needs (nil:
// everywhere, nothing), ok false if h has no such feature: a
// guest.Lookup.
func (h Host) RequiresOf(n string) (*guest.Requires, bool) {
	for _, c := range h.Features {
		if c.Name == n {
			return c.Requires, true
		}
	}
	return nil, false
}

// engineMisfit says why a feature (where it fits: r) cannot be on a
// machine of backend on h's engine, "" if it can: one for rootless
// containers not in a container machine on rootless Podman
// (NestedContainersMisfit, which start refuses).
func (h Host) engineMisfit(s *Settings, r *guest.Requires) string {
	if why := nestedContainersWhy(s.Backend, r, h.onEngineOf(s).EngineCaps); why != "" {
		return "not in " + why
	}
	return ""
}

// SaveMisfit says why setup cannot save s on h, nil if it can: a feature
// that cannot be on without sudo (NoSudoConflict), that does not fit s's
// machine (FeatureMisfit) or h's engine (NestedContainersMisfit). The
// form and the questions refuse these already.
func (s *Settings) SaveMisfit(h Host) error {
	if err := s.NoSudoConflict(h.GroupsOf); err != nil {
		return err
	}
	if err := s.FeatureMisfit(h.RequiresOf); err != nil {
		return err
	}
	return s.NestedContainersMisfit(h.RequiresOf, h.onEngineOf(s).EngineCaps)
}

// dropMisfitFeatures takes the features out of s that do not fit its
// backend and Linux, clash with another (the one whose unfit names the
// other: podman beside docker on alma8), or lack what they need
// (FeatureMisfit), or do not fit h's engine (engineMisfit), after one
// of those changed: a feature switched off takes those that need it
// with it at once (and those that need those). It never switches one
// on.
func (s *Settings) dropMisfitFeatures(h Host) {
	for {
		m := s.Machine()
		fs := slices.DeleteFunc(s.FeatureNames(), func(n string) bool {
			r, _ := h.RequiresOf(n)
			return r.Misfit(m, h.RequiresOf) != "" || h.engineMisfit(s, r) != ""
		})
		if len(fs) == len(m.Features) {
			return
		}
		s.Features = strings.Join(fs, ",")
	}
}

// dropGroupFeatures takes the features out of s that cannot be on
// without sudo (NoSudoConflict).
func (s *Settings) dropGroupFeatures(h Host) {
	fs := slices.DeleteFunc(s.FeatureNames(), func(n string) bool { return len(h.GroupsOf(n)) > 0 })
	s.Features = strings.Join(fs, ",")
}

// featureRows are the form's row of the features, none if there are
// none: what is on, how many of how many, and a Sub of them all, one
// row each, on or off, with its summary, under a heading per kind
// (shipped, yours, and one s has that is not there, a feature of the
// user's removed since, to take it out) when there is more than one
// kind. Typing on any of them sets all at once ("docker build", "none").
func featureRows(s *Settings, h Host) []ui.Row {
	cs := slices.Clone(h.Features)
	for _, n := range s.FeatureNames() {
		if !slices.ContainsFunc(cs, func(c FeatureChoice) bool { return c.Name == n }) {
			cs = append(cs, FeatureChoice{Name: n, Summary: "not found: neither built in nor in ~/.config/vmchamp/features", Gone: true})
		}
	}
	if len(cs) == 0 {
		return nil
	}
	set := func(a string) error { return s.setFeatures(h, a) }
	kinds := []struct {
		heading string
		of      func(FeatureChoice) bool
	}{
		{"shipped", func(c FeatureChoice) bool { return !c.User && !c.Gone }},
		{"yours", func(c FeatureChoice) bool { return c.User }},
		{"not found", func(c FeatureChoice) bool { return c.Gone }},
	}
	headings := 0
	for _, k := range kinds {
		if slices.ContainsFunc(cs, k.of) {
			headings++
		}
	}
	var sub []ui.Row
	for _, k := range kinds {
		first := true
		for _, c := range cs {
			if !k.of(c) {
				continue
			}
			if first && headings > 1 {
				sub = append(sub, ui.Row{Heading: k.heading})
			}
			first = false
			sub = append(sub, featureRow(s, h, c, set))
		}
	}
	return []ui.Row{{
		Label: "features",
		Value: func() string { return cmp.Or(strings.Join(s.FeatureNames(), " "), "none") },
		Note:  func() string { return fmt.Sprintf("%d of %d", len(s.FeatureNames()), len(cs)) },
		Help:  "→ opens the list to switch them on and off; " + featuresHelp,
		Set:   set,
		Sub:   sub,
	}}
}

// setFeatures sets s's features to those a names (ParseFeatures: by
// commas or spaces, none), all at once: each one of h's, or one s has
// already (one of the user's removed since); together they must fit
// (NoSudoConflict, FeatureMisfit, NestedContainersMisfit), else s
// stays and the error says why. The form's typed features and setup
// features=… both take it.
func (s *Settings) setFeatures(h Host, a string) error {
	fs, err := ParseFeatures(a)
	if err != nil {
		return err
	}
	for _, n := range fs {
		if _, ok := h.RequiresOf(n); !ok && !slices.Contains(s.FeatureNames(), n) {
			names := make([]string, len(h.Features))
			for i, c := range h.Features {
				names[i] = c.Name
			}
			return fmt.Errorf("no feature %s (there are: %s)", n, strings.Join(names, ", "))
		}
	}
	try := &Settings{NoSudo: s.NoSudo, Backend: s.Backend, Distro: s.Distro, Nested: s.Nested, Features: strings.Join(fs, ",")}
	if err := try.NoSudoConflict(h.GroupsOf); err != nil {
		return err
	}
	if err := try.FeatureMisfit(h.RequiresOf); err != nil {
		return err
	}
	if err := try.NestedContainersMisfit(h.RequiresOf, h.onEngineOf(s).EngineCaps); err != nil {
		return err
	}
	s.Features = strings.Join(fs, ",")
	return nil
}

// featureRow is feature c's row in the features' Sub: on or off, its
// summary beside it; set takes what is typed. One that does not fit,
// clashes with one that is on (either's requires' unfit: podman and
// docker on alma8, guest.ClashWith), or lacks what it needs (another
// feature, nested), is locked off with why; switching on what it needs
// makes it choosable, off again takes it out at once
// (dropMisfitFeatures).
func featureRow(s *Settings, h Host, c FeatureChoice, set func(string) error) ui.Row {
	on := func() bool { return slices.Contains(s.FeatureNames(), c.Name) }
	help := featuresHelp
	if c.User {
		help = "yours, from ~/.config/vmchamp/features/" + c.Name + ".toml; " + help
	}
	return ui.Row{
		Label: c.Name,
		Value: func() string { return yesNo(on()) },
		Note: func() string {
			// On, from a settings file, where it does not fit: setup's
			// save refuses it until it is off.
			if !on() {
				return c.Summary // locked: Locked's why stands instead
			}
			if why := c.Requires.Misfit(s.Machine(), h.RequiresOf); why != "" {
				return "does not fit: " + why
			}
			if why := h.engineMisfit(s, c.Requires); why != "" {
				return "does not fit: " + why
			}
			return c.Summary
		},
		Help: help,
		Locked: func() string {
			if on() {
				return ""
			}
			if why := c.Requires.Possible(s.Machine(), h.RequiresOf); why != "" {
				return why
			}
			if why := h.engineMisfit(s, c.Requires); why != "" {
				return why
			}
			if why := guest.ClashWith(c.Name, s.Machine(), h.RequiresOf); why != "" {
				return why
			}
			if why := c.Requires.Missing(s.Machine(), h.RequiresOf); why != "" {
				return why
			}
			if s.NoSudo && len(c.Groups) > 0 {
				return "not with sudo no: group " + strings.Join(c.Groups, ", ") + " can be root"
			}
			return ""
		},
		Move: func(d int) {
			if toggle(on(), d) == on() {
				return
			}
			fs := s.FeatureNames()
			if on() {
				fs = slices.DeleteFunc(fs, func(n string) bool { return n == c.Name })
			} else {
				fs = append(fs, c.Name)
			}
			slices.Sort(fs)
			s.Features = strings.Join(fs, ",")
			s.dropMisfitFeatures(h)
		},
		Set: set,
	}
}

// featuresHelp is the features' help in setup.
const featuresHelp = "installed once per Linux and set of features into a cache every project with them shares; typed: all at once, as docker build or none"

// noVMsWhy is h.NoVMs for after a note, as " (no /dev/kvm)".
func noVMsWhy(h Host) string {
	if h.NoVMs == "" {
		return ""
	}
	return " (" + h.NoVMs + ")"
}

// family is a group of Linuxes, for the form's linux row; its version
// row picks one of ds, the first when the family is chosen.
type family struct {
	name string
	ds   []*plan.Distro
}

// families hold every Linux of plan.Distros and plan.MoreDistros, once:
// guest.Families' (a feature's requires names them too).
var families = func() []family {
	var fs []family
	for _, gf := range guest.Families {
		f := family{name: gf.Name}
		for _, n := range gf.Distros {
			if d := plan.DistroByName(n); d != nil {
				f.ds = append(f.ds, d)
			}
		}
		fs = append(fs, f)
	}
	return fs
}()

// supportedFamilies are the families with what this host can run of them.
func supportedFamilies() []family {
	var fs []family
	for _, f := range families {
		if ds := supported(f.ds); len(ds) > 0 {
			fs = append(fs, family{f.name, ds})
		}
	}
	return fs
}

// stop is the index d (-1 ←, +1 →; 0, space, as →) from i of n
// choices, stopping at the first and the last; from none (i < 0) the
// first, with d < 0 the last.
func stop(i, d, n int) int {
	switch {
	case i < 0 && d < 0:
		return n - 1
	case i < 0:
		return 0
	case d < 0:
		return max(i-1, 0)
	}
	return min(i+1, n-1)
}

// toggle is a yes/no row's new value of b, by Move's d: → (+1) yes,
// ← (-1) no, space (0) the other.
func toggle(b bool, d int) bool {
	if d == 0 {
		return !b
	}
	return d > 0
}

// next is the multiple of step after n (d > 0) or before it.
func next(n, step, d int) int {
	if d > 0 {
		return n/step*step + step
	}
	return (n - 1) / step * step
}

// setInt is a Row's Set of *p: what parse reads, p untouched if it fails.
func setInt(p *int, parse func(string) (int, error)) func(string) error {
	return func(a string) error {
		n, err := parse(a)
		if err == nil {
			*p = n
		}
		return err
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

var diskHelp = fmt.Sprintf("GiB for the image, packages and Docker's data, e.g. 100 GiB or 200, %d to %d GiB; the host holds only what is written; a disk only grows, a smaller one is a new machine", minDiskGiB, MaxDiskGiB)

const (
	backendHelp   = "vm: a VM of its own (QEMU, built into vmchamp) that boots the distro's own kernel; container: a container of the host's engine (Docker or Podman), for hosts without VMs: it shares the host's kernel"
	agentHelp     = "forward the ssh agent into the machine: git over ssh with your keys"
	clipboardHelp = "yes: vmchamp-copy in the machine sets this host's clipboard, a notification tells each time · quiet: the same without notification · no: refused; applies at once"
	nestedHelp    = "allow VMs inside the machine (nested KVM)"
	networkHelp   = "all: everything is allowed · internet: the internet only, no LAN or host · filtered: only what you allow (vmchamp filter) · closed: no network"
	sudoHelp      = "yes: sudo without a password · no: no sudo, no root at all"
	// sudoRootfulHelp follows sudoHelp on backend container on a rootful
	// engine (named by %s), where root in the machine owns the bind
	// mounts.
	sudoRootfulHelp = " · careful on %s: root in the machine is root on the host for /work and the home"
	cloneHelp       = "/work is a git repo of the machine's own, not this directory: vmchamp pull fetches its commits, git push vmchamp gives it yours, so the machine cannot plant git hooks or config the host runs"
	// noGitNote stands by clone where the project directory is no git repo.
	noGitNote = "no .git found"
	noGitHelp = "clone needs the project directory to be a git repo: git init there, then vmchamp setup again"
)

// sizeHelp is the size row's help: each of ps (Presets, which depend on
// the host) with its CPUs and memory, then how to set a size of one's own.
func sizeHelp(ps []Preset) string {
	ls := make([]string, len(ps))
	for i, p := range ps {
		ls[i] = fmt.Sprintf("%s: %s, %s", p.Name, cpusCount(p.CPUs), FormatMem(p.MemMiB))
	}
	return strings.Join(ls, " · ") + "; cpus and memory in advanced for a size of your own"
}

// cpusCount is n CPUs in words: "1 CPU", "4 CPUs".
func cpusCount(n int) string {
	if n == 1 {
		return "1 CPU"
	}
	return strconv.Itoa(n) + " CPUs"
}

func cpusHelp(h Host) string {
	if h.CPUs > 0 {
		return fmt.Sprintf("a number from 1 to %d, the host's CPUs", h.CPUs)
	}
	return "a number, at least 1"
}

func memHelp(h Host) string {
	if c := MemCap(h); c > 0 {
		return fmt.Sprintf("e.g. 8 GiB, 512 MiB or 4096 (MiB), 256 MiB to %s; the host has %s, %s stay free for it", FormatMem(c), hostMem(h), FormatMem(hostReserveMiB))
	}
	return fmt.Sprintf("e.g. 8 GiB, 512 MiB or 4096 (MiB), at least 256 MiB; the host has %s", hostMem(h))
}

// parseDisk reads a disk size in GiB: "20 GiB", "20g", "20gb" or "20",
// minDiskGiB to MaxDiskGiB.
func parseDisk(a string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(a), "b"), "i"), "g")))
	if err != nil || n < minDiskGiB {
		return 0, fmt.Errorf("%q is not a disk size", a)
	}
	if n > MaxDiskGiB {
		return 0, fmt.Errorf("%d GiB is more than a disk may have (at most %d GiB): a disk never shrinks", n, MaxDiskGiB)
	}
	return n, nil
}

// cpusParser reads a number of CPUs for a machine on h: at least 1, at
// most h's.
func cpusParser(h Host) func(string) (int, error) {
	return func(a string) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(a))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("%q is not a number of CPUs", a)
		}
		if h.CPUs > 0 && n > h.CPUs {
			return 0, fmt.Errorf("%d CPUs are more than the host has (at most %d)", n, h.CPUs)
		}
		return n, nil
	}
}

// memParser reads an amount of memory for a machine on h: at least
// minMemMiB, at most MemCap.
func memParser(h Host) func(string) (int, error) {
	return func(a string) (int, error) {
		b, err := runcfg.ParseMemory(a)
		if err != nil || b < minMemMiB<<20 {
			return 0, errors.New(strconv.Quote(a) + " is not an amount of memory")
		}
		n := int(b >> 20)
		if c := MemCap(h); c > 0 && n > c {
			return 0, fmt.Errorf("%s leaves less than %s to the host (at most %s)", FormatMem(n), FormatMem(hostReserveMiB), FormatMem(c))
		}
		return n, nil
	}
}

// SudoHelp is the help on the sudo setting for backend on h's engine: on
// container with a rootful engine (Docker, rootful Podman; one setup did
// not ask counts as Docker) it warns what root in the machine means on
// the host. On a rootless engine root in the machine is the user's own
// ids on the host.
func SudoHelp(backend string, h Host) string {
	switch {
	case !engine.CapsOf(backend).HostEngine || h.EngineCaps.Rootless:
		return sudoHelp
	case h.EngineCaps.Podman:
		return sudoHelp + fmt.Sprintf(sudoRootfulHelp, "rootful Podman")
	}
	return sudoHelp + fmt.Sprintf(sudoRootfulHelp, "Docker")
}

// lacks is a row's Hidden: s's backend takes none of the size settings
// keys (Caps.Sizes).
func lacks(s *Settings, keys ...string) func() bool {
	return func() bool {
		return !slices.ContainsFunc(keys, s.Sizes().Has)
	}
}
