package settings

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Rows are the rows of the setup form (ui.Form) on h, each changing s
// (start from Proposal's settings): what Ask asks, then the advanced row
// with the rest.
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
	backend := ui.Row{
		Label: "backend", Value: func() string { return s.Backend },
		Note:   func() string { return backendNotes[s.Backend] },
		Values: func() []string { return h.Backends() },
	}
	if bs := h.Backends(); len(bs) > 1 {
		backend.Move = func(d int) {
			s.Backend = bs[stop(slices.Index(bs, s.Backend), d, len(bs))]
			s.fixNetwork(h.Vsock)
			s.dropMisfitFeatures(h)
		}
		backend.Ends = func() (bool, bool) { return at(slices.Index(bs, s.Backend), len(bs)) }
	} else if h.NoMachines() {
		backend.Note = func() string { return "no engine and no VMs here" + noVMsWhy(h) }
	} else {
		backend.Note = func() string { return "no VMs here" + noVMsWhy(h) }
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
			// Another family starts at its first version.
			Move: func(d int) {
				s.Distro = fs[stop(fam(), d, len(fs))].ds[0].Name
				s.dropMisfitFeatures(h)
			},
			Ends: func() (bool, bool) { return at(fam(), len(fs)) },
		},
		{
			Label: "version", Value: func() string { return s.Linux().Title },
			// alma8 as a vm on a Mac: grey, the form does not save it.
			Note: s.distroMisfitNote,
			Unusable: func() string {
				if n := s.distroMisfitNote(); n != "" {
					return s.Distro + ": " + n
				}
				return ""
			},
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
			Ends: func() (bool, bool) {
				i := fam()
				if i < 0 {
					return true, true // Move does nothing
				}
				ds := fs[i].ds
				return at(slices.IndexFunc(ds, func(x *plan.Distro) bool { return x.Name == s.Distro }), len(ds))
			},
		},
		{
			Label: "size",
			Value: func() string {
				if i := preset(); i >= 0 {
					return ps[i].Name
				}
				return custom
			},
			Note: func() string { return cpusCount(s.CPUs) + ", " + FormatMem(s.MemMiB) },
			Values: func() []string {
				vs := []string{custom}
				for _, p := range ps {
					vs = append(vs, p.Name)
				}
				return vs
			},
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
			Ends: func() (bool, bool) {
				if i := preset(); i >= 0 {
					return at(i, len(ps))
				}
				// custom: an end where Move finds no size that way
				return !slices.ContainsFunc(ps, func(p Preset) bool { return p.CPUs <= s.CPUs && p.MemMiB <= s.MemMiB }),
					!slices.ContainsFunc(ps, func(p Preset) bool { return p.CPUs >= s.CPUs && p.MemMiB >= s.MemMiB })
			},
			Hidden: lacks(s, engine.SizeCPUs, engine.SizeMemory), // a container takes what the host has
		},
		networkRow(s, h),
		{
			Label: "sudo", Value: func() string { return yesNo(!s.NoSudo) },
			Note:   func() string { return sudoNote(s, h) },
			Values: yesNoValues,
			Move: func(d int) {
				s.NoSudo = !toggle(!s.NoSudo, d)
				if s.NoSudo {
					s.dropGroupFeatures(h)
				}
			},
			Ends: func() (bool, bool) { return yesNoEnds(!s.NoSudo) },
		},
	}
	return append(append(append(rows, mountsRow(s)), featureRows(s, h)...), loginsRow(s, h), devicesRow(s, h), advancedRow(s, h))
}

// GlobalMounts are the mounts of vmchamp's config, every machine's (the
// form shows them with the project's).
var GlobalMounts []mounts.Entry

// mountsRow shows the machine's mounts (package mounts): the form does
// not change them, vmchamp mounts add and rm do (paths are typed best in
// the shell, which completes them).
func mountsRow(s *Settings) ui.Row {
	return ui.Row{
		Label: "mounts",
		Value: func() string {
			var ws []string
			for _, m := range mounts.Merge(GlobalMounts, s.MountEntries()) {
				w := m.Path
				if m.RW {
					w += " (rw)"
				}
				ws = append(ws, w)
			}
			return cmp.Or(strings.Join(ws, " · "), "none")
		},
		Locked: func() string { return "vmchamp mounts add|rm DIR" },
	}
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
		Sub: sub,
	}
}

// advancedRows are the rows of the form's advanced Sub: the size by
// hand, the disk, arch, gpu, git, ssh agent, nested, clone, clipboard and notify; a vm's
// hidden on container.
func advancedRows(s *Settings, h Host) []ui.Row {
	rows := []ui.Row{
		{
			Label: "cpus", Value: func() string { return strconv.Itoa(s.CPUs) },
			Note:   func() string { return fmt.Sprintf("the host has %d", h.CPUs) },
			Values: func() []string { return []string{strconv.Itoa(max(h.CPUs, 99))} },
			Move: func(d int) {
				s.CPUs = max(s.CPUs+cmp.Or(d, 1), 1)
				if h.CPUs > 0 {
					s.CPUs = min(s.CPUs, h.CPUs)
				}
			},
			Ends:   func() (bool, bool) { return s.CPUs <= 1, h.CPUs > 0 && s.CPUs >= h.CPUs },
			Hidden: lacks(s, engine.SizeCPUs),
		},
		{
			Label: "memory", Value: func() string { return FormatMem(s.MemMiB) },
			Note: func() string {
				if c := MemCap(h); c > 0 && s.MemMiB >= c {
					return fmt.Sprintf("max, %s left to the host", FormatMem(hostReserveMiB))
				}
				return "the host has " + hostMem(h)
			},
			// The widest below 2 GiB (256 MiB steps) and the most.
			Values: func() []string { return []string{FormatMem(1792), FormatMem(cmp.Or(MemCap(h), 1024*1024))} },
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
			Ends: func() (bool, bool) {
				c := MemCap(h)
				return s.MemMiB <= minMemMiB, c > 0 && s.MemMiB >= c
			},
			Hidden: lacks(s, engine.SizeMemory),
		},
		{
			Label: "disk", Value: func() string { return strconv.Itoa(s.DiskGiB) + " GiB" },
			Note:   func() string { return "can only grow" },
			Values: func() []string { return []string{strconv.Itoa(MaxDiskGiB) + " GiB"} },
			Move:   func(d int) { s.DiskGiB = min(max(next(s.DiskGiB, 5, cmp.Or(d, 1)), minDiskGiB), MaxDiskGiB) },
			Ends:   func() (bool, bool) { return s.DiskGiB <= minDiskGiB, s.DiskGiB >= MaxDiskGiB },
			Hidden: lacks(s, engine.SizeDisk),
		},
		archRow(s, h),
		gpuRow(s, h),
		gpuMemRow(s, h),
	}
	if h.GitName != "" && h.GitEmail != "" {
		rows = append(rows, ui.Row{
			Label: "git", Value: func() string { return yesNo(s.GitName != "") },
			Note: func() string {
				if s.GitName == "" {
					return "none in the machine"
				}
				return fmt.Sprintf("%s <%s>", s.GitName, s.GitEmail)
			},
			Values: yesNoValues,
			Move: func(d int) {
				if toggle(s.GitName != "", d) {
					s.GitName, s.GitEmail = h.GitName, h.GitEmail
				} else {
					s.GitName, s.GitEmail = "", ""
				}
			},
			Ends: func() (bool, bool) { return yesNoEnds(s.GitName != "") },
		})
	}
	// yesNoRow is a row of b, its note yes or no by b.
	yesNoRow := func(label string, b *bool, yes, no string) ui.Row {
		return ui.Row{Label: label, Value: func() string { return yesNo(*b) }, Values: yesNoValues, Move: func(d int) { *b = toggle(*b, d) },
			Note: func() string { return pick(*b, yes, no) }, Ends: func() (bool, bool) { return yesNoEnds(*b) }}
	}
	// Without a git repo clone is locked, as off.
	clone := yesNoRow("clone", &s.Clone, "own repo, vmchamp pull", "/work is this directory")
	if !h.Git {
		clone.Locked = func() string { return noGitNote }
	}
	return append(rows,
		nestedRow(s, h),
		clone,
		ui.Row{
			Label: "clipboard", Value: func() string { return s.Clipboard.String() },
			Values: func() []string {
				var vs []string
				for _, c := range Clipboards {
					vs = append(vs, c.String())
				}
				return vs
			},
			Note: func() string { return clipboardNotes[s.Clipboard] },
			Move: func(d int) {
				s.Clipboard = Clipboards[stop(slices.Index(Clipboards, s.Clipboard), d, len(Clipboards))]
			},
			Ends: func() (bool, bool) { return at(slices.Index(Clipboards, s.Clipboard), len(Clipboards)) },
		},
		ui.Row{
			Label: "notify", Value: func() string { return yesNo(!s.NoNotify) }, Values: yesNoValues,
			Note: func() string { return pick(!s.NoNotify, "notices on this host", "no notices here") },
			Move: func(d int) { s.NoNotify = !toggle(!s.NoNotify, d) },
			Ends: func() (bool, bool) { return yesNoEnds(!s.NoNotify) },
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
	add(s.Emulated(), "arch", s.MachineArch())
	cs = append(cs, gpuChanges(s)...)
	if h.GitName != "" && h.GitEmail != "" {
		add((s.GitName != "") != (d.GitName != ""), "git", yesNo(s.GitName != ""))
	}
	add(sz.Has(engine.SizeNested) && s.Nested != d.Nested, "nested", yesNo(s.Nested))
	add(s.Clone != d.Clone, "clone", yesNo(s.Clone))
	add(s.Clipboard != d.Clipboard, "clipboard", s.Clipboard.String())
	add(s.NoNotify != d.NoNotify, "notify", yesNo(!s.NoNotify))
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

// engineMisfit says why a feature with requires r cannot be on s's machine
// on h's engine, "" if it can (NestedContainersMisfit).
func (h Host) engineMisfit(s *Settings, r *guest.Requires) string {
	if why := nestedContainersWhy(s.Backend, r, h.onEngineOf(s).EngineCaps); why != "" {
		return "not in " + why
	}
	return ""
}

// SaveMisfit says why setup cannot save s on h (DistroMisfit, NoSudoConflict,
// FeatureMisfit, NestedContainersMisfit), nil if it can; a last check, the
// form and KEY=VALUE refuse these already.
func (s *Settings) SaveMisfit(h Host) error {
	if err := s.DistroMisfit(); err != nil {
		return err
	}
	if err := s.ArchMisfit(); err != nil {
		return err
	}
	if err := s.NoSudoConflict(h.GroupsOf); err != nil {
		return err
	}
	if err := s.FeatureMisfit(h.RequiresOf); err != nil {
		return err
	}
	return s.NestedContainersMisfit(h.RequiresOf, h.onEngineOf(s).EngineCaps)
}

// dropMisfitFeatures takes out of s the features that no longer fit
// (FeatureMisfit, engineMisfit) after the backend, Linux, nested or features
// changed, repeating so dependents of dependents go too. It never switches
// one on.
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

// featureRows is the form's features row (none without features): a Sub
// with one row per feature, under a heading per kind (shipped, yours, not
// found) when there is more than one. Typing sets all at once ("docker
// build", "none").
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
			sub = append(sub, featureRow(s, h, c))
		}
	}
	return []ui.Row{{
		Label: "features",
		Value: func() string { return cmp.Or(strings.Join(s.FeatureNames(), " "), "none") },
		Note:  func() string { return fmt.Sprintf("%d of %d", len(s.FeatureNames()), len(cs)) },
		Sub:   sub,
	}}
}

// setFeatures sets s's features to those a names (ParseFeatures), each one
// of h's or already in s; together they must fit (NoSudoConflict,
// FeatureMisfit, NestedContainersMisfit), else s stays and the error says
// why.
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
	try := &Settings{NoSudo: s.NoSudo, Backend: s.Backend, Distro: s.Distro, Nested: s.Nested, GPU: s.GPU, Features: strings.Join(fs, ",")}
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

// featureRow is feature c's row in the features' Sub. One that does not
// fit, clashes with one that is on (guest.ClashWith) or lacks what it needs
// is locked off with why.
func featureRow(s *Settings, h Host, c FeatureChoice) ui.Row {
	on := func() bool { return slices.Contains(s.FeatureNames(), c.Name) }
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
		Ends:   func() (bool, bool) { return yesNoEnds(on()) },
		Values: yesNoValues,
	}
}

// nestedRow is the form's nested row: locked off on an emulated machine,
// which has no KVM inside; nested on there cannot be saved (ArchMisfit).
func nestedRow(s *Settings, h Host) ui.Row {
	return ui.Row{
		Label: "nested", Value: func() string { return yesNo(s.Nested) }, Values: yesNoValues, Hidden: lacks(s, engine.SizeNested),
		Note: func() string { return pick(s.Nested, "VMs inside, group kvm", "no VMs inside") },
		// Off takes out the features that need it (kvm).
		Move: func(d int) { s.Nested = toggle(s.Nested, d); s.dropMisfitFeatures(h) },
		Ends: func() (bool, bool) { return yesNoEnds(s.Nested) },
		Locked: func() string {
			if s.Emulated() && !s.Nested {
				return "no VMs inside an emulated " + s.MachineArch() + " machine (no KVM there)"
			}
			return ""
		},
		Unusable: func() string {
			if s.Emulated() && s.Nested {
				return nestedEmulatedWhy(s.MachineArch())
			}
			return ""
		},
	}
}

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

// authValue is s's setting auth as the form shows it: none or the tools.
func authValue(s *Settings) string {
	if len(s.Auth) == 0 {
		return "none"
	}
	return strings.Join(s.Auth, " ")
}

// loginDescs say what each tool of AuthTools gets from vmchamp auth.
var loginDescs = map[string]string{
	"claude": "Claude Code gets the login of vmchamp auth claude",
	"codex":  "Codex gets the login of vmchamp auth codex",
	"ssh":    "keys of the vmchamp ssh agent",
}

// loginsRow is the form's logins row, the setting auth: a Sub with a tick
// per tool of AuthTools, as the features. Runtime, not a feature: no
// rebuild (claude, codex: the bridge of the machine hands the login on, live;
// ssh: the ssh entry start writes). A ticked claude without a login on the
// host (Host.LoginWarns) warns in yellow, but saves: the machine gets the
// login once there is one.
func loginsRow(s *Settings, h Host) ui.Row {
	var sub []ui.Row
	for _, t := range AuthTools {
		on := func() bool { return slices.Contains(s.Auth, t) }
		sub = append(sub, ui.Row{
			Label: t, Value: func() string { return yesNo(on()) }, Values: yesNoValues,
			Note: func() string { return loginDescs[t] },
			Warn: func() string { return pick(on(), h.LoginWarns[t], "") },
			Move: func(d int) {
				if toggle(on(), d) == on() {
					return
				}
				if on() {
					s.Auth = slices.DeleteFunc(slices.Clone(s.Auth), func(o string) bool { return o == t })
				} else {
					s.Auth = append(slices.Clone(s.Auth), t)
				}
				slices.Sort(s.Auth)
				if len(s.Auth) == 0 {
					s.Auth = nil
				}
			},
			Ends: func() (bool, bool) { return yesNoEnds(on()) },
		})
	}
	return ui.Row{
		Label: "logins",
		Value: func() string { return authValue(s) },
		Note:  func() string { return fmt.Sprintf("%d of %d", len(s.Auth), len(AuthTools)) },
		Warn: func() string {
			var ws []string
			for _, t := range s.Auth {
				if w := h.LoginWarns[t]; w != "" {
					ws = append(ws, w)
				}
			}
			return strings.Join(ws, " · ")
		},
		Sub: sub,
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// The form says beside a value what it means (the notes); its rows take
// no typing (only setup's name row does); vmchamp setup --help and
// guide/setup.md explain more.

const (
	// noGitNote stands by clone where the project directory is no git repo.
	noGitNote = "no .git found"
	noGitHelp = "the project directory is no git repo"
)

// yesNoValues are a yes/no row's Values.
func yesNoValues() []string { return []string{"yes", "no"} }

// backendNotes say beside the backend what it is.
var backendNotes = map[string]string{
	engine.BackendVM:        "own VM, own kernel",
	engine.BackendContainer: containerNote(engine.OnMac()),
}

// containerNote is the container backend's note: on a Mac its kernel is the
// engine VM's, said in the 30 columns a note has.
func containerNote(mac bool) string {
	if mac {
		return "shares the engine VM kernel"
	}
	return "shares " + engine.CapsOf(engine.BackendContainer).Aside
}

// networkRow is the form's network row: the backend's modes, and while
// the machine runs (h.Running) internet and all until it stops
// (Settings.NetworkUntilStop), which keep the saved mode; each only
// when it is not the saved mode, none from closed (untilStopOffered).
func networkRow(s *Settings, h Host) ui.Row {
	saved := s.Network
	// values are the row's choices: modes, then MODE-until-stop.
	values := func() []string {
		ns := engine.CapsOf(s.Backend).Networks(h.Vsock)
		if !untilStopOffered(h, saved) {
			return ns
		}
		for _, v := range untilStopValues(ns) {
			if mode, _ := ParseUntilStop(v); mode != saved {
				ns = append(ns, v)
			}
		}
		return ns
	}
	cur := func() string {
		if s.NetworkUntilStop != "" {
			return s.NetworkUntilStop + UntilStopSuffix
		}
		return s.Network
	}
	return ui.Row{
		Label: "network",
		Value: func() string {
			if s.NetworkUntilStop != "" {
				return s.NetworkUntilStop + " (until stop)"
			}
			return s.Network
		},
		Values: func() []string {
			vs := engine.Caps{}.Networks(true)
			if h.Running {
				vs = append(vs, engine.NetInternet+" (until stop)")
			}
			return vs
		},
		Note: func() string {
			if s.NetworkUntilStop != "" {
				return "the running machine until it stops, then " + saved + " again (saved)"
			}
			return cmp.Or(engine.ClosedNeeds(s.Backend, h.Vsock), networkNotes[s.Network])
		},
		Move: func(d int) {
			vs := values()
			v := vs[stop(slices.Index(vs, cur()), d, len(vs))]
			if mode, ok := ParseUntilStop(v); ok {
				s.Network, s.NetworkUntilStop = saved, mode
				return
			}
			s.Network, s.NetworkUntilStop = v, ""
		},
		Ends: func() (bool, bool) {
			vs := values()
			return at(slices.Index(vs, cur()), len(vs))
		},
	}
}

// networkNotes say beside a network mode what gets out.
var networkNotes = map[string]string{
	engine.NetAll:      "everything allowed",
	engine.NetInternet: "internet only, no LAN or host",
	engine.NetFiltered: "only what you allow",
	engine.NetClosed:   "no network at all",
}

// clipboardNotes say beside the clipboard setting what vmchamp-copy does.
var clipboardNotes = map[Clipboard]string{
	ClipboardYes:   "vmchamp-copy, with a notice",
	ClipboardQuiet: "vmchamp-copy, no notice",
	ClipboardNo:    "vmchamp-copy refused",
}

// sudoNote says beside sudo what it means for s on h: on a rootful
// engine's container root in the machine is root on the host's files.
func sudoNote(s *Settings, h Host) string {
	switch {
	case s.NoSudo:
		return "no root at all"
	case rootfulContainer(s.Backend, h.onEngineOf(s)):
		return "root here is root on /work"
	}
	return "sudo without password"
}

// rootfulContainer tells whether backend runs on h's engine rootful
// (Docker, rootful Podman; one setup did not ask counts as Docker).
func rootfulContainer(backend string, h Host) bool {
	return engine.CapsOf(backend).HostEngine && !h.EngineCaps.Rootless && engine.RootIsHostRoot()
}

// at is a Row's Ends for the value at i of n: the first, the last.
func at(i, n int) (first, last bool) { return i == 0, i == n-1 }

// yesNoEnds is a yes/no Row's Ends: no is the first (←), yes the last (→).
func yesNoEnds(yes bool) (first, last bool) { return !yes, yes }

// pick is yes if b, else no.
func pick(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

// cpusCount is n CPUs in words: "1 CPU", "4 CPUs".
func cpusCount(n int) string {
	if n == 1 {
		return "1 CPU"
	}
	return strconv.Itoa(n) + " CPUs"
}

// parseDisk reads a disk size in GiB: "20 GiB", "20g", "20gb" or "20",
// minDiskGiB to MaxDiskGiB.
func parseDisk(a string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(a), "b"), "i"), "g")))
	if err != nil || n < minDiskGiB {
		return 0, fmt.Errorf("%q is not a disk size (%d to %d GiB)", a, minDiskGiB, MaxDiskGiB)
	}
	if n > MaxDiskGiB {
		return 0, fmt.Errorf("%d GiB is too big: at most %d GiB", n, MaxDiskGiB)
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
			return 0, fmt.Errorf("%q is not an amount of memory: at least %s, as 8G or 512M", a, FormatMem(minMemMiB))
		}
		n := int(b >> 20)
		if c := MemCap(h); c > 0 && n > c {
			return 0, fmt.Errorf("%s leaves less than %s to the host (at most %s)", FormatMem(n), FormatMem(hostReserveMiB), FormatMem(c))
		}
		return n, nil
	}
}

// lacks is a row's Hidden: s's backend takes none of the size settings
// keys (Caps.Sizes).
func lacks(s *Settings, keys ...string) func() bool {
	return func() bool {
		return !slices.ContainsFunc(keys, s.Sizes().Has)
	}
}
