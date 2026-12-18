package guest

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Requires is where a feature fits (a manifest's "requires"): kinds of
// machine, Linuxes, and what else it needs (features, /dev/kvm, or one of
// several alternatives). An empty list means any. The host enforces it;
// vmchamp-info uses it only to list available features.
type Requires struct {
	// Kind are kinds of machine (RequireKinds): vm (its own kernel),
	// container (the host's).
	Kind []string `json:"kind,omitempty" toml:"kind,omitempty"`
	// Linux are settings names (debian-oldstable, alma9) or family names
	// (Families), which stand for all of their Linuxes.
	Linux []string `json:"linux,omitempty" toml:"linux,omitempty"`
	// Features are other features the machine must have on too.
	Features []string `json:"features,omitempty" toml:"features,omitempty"`
	// KVM: the machine must have /dev/kvm (nested on a vm).
	KVM bool `json:"kvm,omitempty" toml:"kvm,omitempty"`
	// GPU, if set: the machine must have gpu native (the setting); the
	// text is the hint that follows the refusal ("without a GPU: feature
	// desktop").
	GPU string `json:"gpu,omitempty" toml:"gpu,omitempty"`
	// Any are alternatives: one of them met is enough.
	Any []Alternative `json:"any,omitempty" toml:"any,omitempty"`
	// Hint follows the reason a machine's kind or Linux does not fit.
	Hint string `json:"hint,omitempty" toml:"hint,omitempty"`
	// Unfit are machines it does not work on although Kind and Linux
	// allow them, or clashes with other features (Clash).
	Unfit []Unfit `json:"unfit,omitempty" toml:"unfit,omitempty"`

	// What it needs of a container machine, which denies both otherwise.
	// UserNS: it creates user namespaces (rootless containers, browser
	// sandbox). Setuid: it runs a setuid or file-capability helper
	// (newuidmap), which no_new_privs (set without sudo) would ignore.
	UserNS bool `json:"userns,omitempty" toml:"userns,omitempty"`
	Setuid bool `json:"setuid,omitempty" toml:"setuid,omitempty"`
}

// Alternative is one of Requires.Any: features the machine must have
// on, /dev/kvm (a vm with nested), or both.
type Alternative struct {
	Features []string `json:"features,omitempty" toml:"features,omitempty"`
	KVM      bool     `json:"kvm,omitempty" toml:"kvm,omitempty"`
}

// Unfit is one of Requires.Unfit: machines of one of Kind and one of
// Linux (empty: any) and, with Features, all of those on (a clash), and
// Why it does not work there.
type Unfit struct {
	Kind     []string `json:"kind,omitempty" toml:"kind,omitempty"`
	Linux    []string `json:"linux,omitempty" toml:"linux,omitempty"`
	Features []string `json:"features,omitempty" toml:"features,omitempty"`
	Why      string   `json:"why" toml:"why"`
}

// takes tells whether u names a machine of kind with the Linux distro,
// whatever its features: Fits takes those without Features only.
func (u Unfit) takes(kind, distro string) bool {
	return (len(u.Kind) == 0 || slices.Contains(u.Kind, kind)) &&
		(len(u.Linux) == 0 || slices.Contains(u.Linux, distro) || slices.Contains(u.Linux, FamilyOf(distro)))
}

// clashes tells whether u is a clash that applies to m.
func (u Unfit) clashes(m Machine) bool {
	return len(u.Features) > 0 && u.takes(m.Kind, m.Distro) &&
		!slices.ContainsFunc(u.Features, func(f string) bool { return !slices.Contains(m.Features, f) })
}

// clashText is u, a clash on m, as "not with docker on alma8: why".
func (u Unfit) clashText(m Machine) string {
	return "not with " + strings.Join(u.Features, " and ") + u.on(m.Kind, m.Distro) + ": " + u.Why
}

// on names what u restricts on a machine of kind with distro, as
// " on a container with alma8", " on a vm" or " on alma10" ("": all).
func (u Unfit) on(kind, distro string) string {
	switch {
	case len(u.Kind) > 0 && len(u.Linux) > 0:
		return " on a " + kind + " with " + distro
	case len(u.Kind) > 0:
		return " on a " + kind
	case len(u.Linux) > 0:
		return " on " + distro
	}
	return ""
}

// Machine is what a feature's Requires are checked against. CanKVM: its
// backend supports nested; Nested: it is on.
type Machine struct {
	Kind, Distro   string
	CanKVM, Nested bool
	// GPU: the machine has gpu native.
	GPU      bool
	Features []string
}

// kvm tells whether m has /dev/kvm: nested on one that can have it.
func (m Machine) kvm() bool { return m.CanKVM && m.Nested }

// The kinds of machine Requires.Kind names (engine.Kind's names).
const (
	KindVM        = "vm"
	KindContainer = "container"
)

// The engines a container machine can be on (engine.KindDocker's names),
// as Info.Engine says them.
const (
	EngineDocker = "docker"
	EnginePodman = "podman"
)

// Lookup is a feature's Requires by name (nil: everywhere), ok false if
// there is no such feature.
type Lookup func(name string) (r *Requires, ok bool)

// CatalogLookup is the Lookup of the features of cat.
func CatalogLookup(cat map[string]*Feature) Lookup {
	return func(n string) (*Requires, bool) {
		f := cat[n]
		if f == nil {
			return nil, false
		}
		return f.Requires, true
	}
}

// Needs tells what the features names need of a container machine.
func Needs(cat map[string]*Feature, names []string) (userns, setuid bool) {
	for _, n := range names {
		if f := cat[n]; f != nil && f.Requires != nil {
			userns = userns || f.Requires.UserNS
			setuid = setuid || f.Requires.Setuid
		}
	}
	return userns, setuid
}

// RequireKinds are the kinds Requires.Kind may name.
var RequireKinds = []string{KindVM, KindContainer}

// check refuses unknown names and meaningless needs (itself, an empty
// alternative).
func (r *Requires) check(name string) error {
	if r == nil {
		return nil
	}
	for _, k := range r.Kind {
		if !slices.Contains(RequireKinds, k) {
			return fmt.Errorf("feature %s: requires: kind %q: want one of %s", name, k, strings.Join(RequireKinds, ", "))
		}
	}
	for _, l := range r.Linux {
		if !knownLinux(l) {
			return fmt.Errorf("feature %s: requires: linux %q: want a family (%s) or a Linux by its settings name (debian-oldstable, alma9, …)", name, l, strings.Join(familyNames(), ", "))
		}
	}
	checkFeatures := func(where string, fs []string) error {
		for _, f := range fs {
			switch {
			case !ValidName(f):
				return fmt.Errorf("feature %s: requires: %sfeatures: %q is not a feature name", name, where, f)
			case f == name:
				return fmt.Errorf("feature %s: requires: %sfeatures: itself", name, where)
			}
		}
		return nil
	}
	if err := checkFeatures("", r.Features); err != nil {
		return err
	}
	for i, a := range r.Any {
		where := fmt.Sprintf("any[%d]: ", i)
		if len(a.Features) == 0 && !a.KVM {
			return fmt.Errorf("feature %s: requires: %sempty: want features or kvm", name, where)
		}
		if err := checkFeatures(where, a.Features); err != nil {
			return err
		}
	}
	if strings.ContainsAny(r.Hint, "\n\r\t") || len(r.Hint) > 200 {
		return fmt.Errorf("feature %s: requires: hint: one line of at most 200 characters", name)
	}
	for i, u := range r.Unfit {
		for _, k := range u.Kind {
			if !slices.Contains(RequireKinds, k) {
				return fmt.Errorf("feature %s: requires: unfit[%d]: kind %q: want one of %s", name, i, k, strings.Join(RequireKinds, ", "))
			}
		}
		for _, l := range u.Linux {
			if !knownLinux(l) {
				return fmt.Errorf("feature %s: requires: unfit[%d]: linux %q: want a family (%s) or a Linux by its settings name", name, i, l, strings.Join(familyNames(), ", "))
			}
		}
		if err := checkFeatures(fmt.Sprintf("unfit[%d]: ", i), u.Features); err != nil {
			return err
		}
		switch {
		case len(u.Kind) == 0 && len(u.Linux) == 0 && len(u.Features) == 0:
			return fmt.Errorf("feature %s: requires: unfit[%d]: names no machine: want kind, linux or features", name, i)
		case u.Why == "" || strings.ContainsAny(u.Why, "\n\r\t") || len(u.Why) > 200:
			return fmt.Errorf("feature %s: requires: unfit[%d]: why: one line of at most 200 characters", name, i)
		}
	}
	return nil
}

func familyNames() []string {
	var ns []string
	for _, f := range Families {
		ns = append(ns, f.Name)
	}
	return ns
}

// knownLinux tells whether l is a family's name or a Linux's.
func knownLinux(l string) bool {
	return slices.Contains(familyNames(), l) || FamilyOf(l) != ""
}

// Fits says why a machine of kind with the Linux distro cannot have the
// feature ("vm only", "only on debian, ubuntu", plus Hint), "" if it can.
// Kind and Linux only: Possible, Clash and Missing say the rest.
func (r *Requires) Fits(kind, distro string) string {
	if r == nil {
		return ""
	}
	var why string
	switch {
	case len(r.Kind) > 0 && !slices.Contains(r.Kind, kind):
		why = strings.Join(r.Kind, " or ") + " only"
	case len(r.Linux) > 0 && !slices.Contains(r.Linux, distro) && !slices.Contains(r.Linux, FamilyOf(distro)):
		why = "only on " + strings.Join(r.Linux, ", ")
	default:
		for _, u := range r.Unfit {
			if len(u.Features) == 0 && u.takes(kind, distro) {
				return "not" + cmp.Or(u.on(kind, distro), " here") + ": " + u.Why
			}
		}
		return ""
	}
	if r.Hint != "" {
		why += ": " + r.Hint
	}
	return why
}

// Possible says why the feature can never be on a machine like m,
// whatever its features and nested are; "" if some choice makes it fit.
func (r *Requires) Possible(m Machine, of Lookup) string {
	return r.possible(m, of, nil)
}

func (r *Requires) possible(m Machine, of Lookup, seen []*Requires) string {
	if r == nil {
		return ""
	}
	if why := r.Fits(m.Kind, m.Distro); why != "" {
		return why
	}
	if slices.Contains(seen, r) {
		return "" // a cycle: what it needs is checked on its way in
	}
	seen = append(seen, r)
	if why := featuresPossible(r.Features, m, of, seen); why != "" {
		return why
	}
	if r.KVM && !m.CanKVM {
		return "needs " + kvmText(m.CanKVM)
	}
	if len(r.Any) > 0 && len(r.possibleAny(m, of, seen)) == 0 {
		return "needs " + r.anyText(r.Any, m.CanKVM)
	}
	return ""
}

// featuresPossible says why one of fs can never be on such a machine.
func featuresPossible(fs []string, m Machine, of Lookup, seen []*Requires) string {
	for _, f := range fs {
		fr, ok := of(f)
		if !ok {
			return "needs " + f + " (no such feature)"
		}
		if why := fr.possible(m, of, seen); why != "" {
			return "needs " + f + " (" + why + ")"
		}
	}
	return ""
}

// possibleAny are the alternatives of r.Any that some choice of
// features and nested meets on such a machine.
func (r *Requires) possibleAny(m Machine, of Lookup, seen []*Requires) []Alternative {
	var as []Alternative
	for _, a := range r.Any {
		if a.KVM && !m.CanKVM {
			continue
		}
		if featuresPossible(a.Features, m, of, seen) != "" {
			continue
		}
		as = append(as, a)
	}
	return as
}

// Missing says what m lacks beyond kind and Linux ("needs docker or
// podman, or nested on"), "" if nothing. Of Any it names only the
// alternatives m could have.
func (r *Requires) Missing(m Machine, of Lookup) string {
	if r == nil {
		return ""
	}
	var lack []string
	for _, f := range r.Features {
		if !slices.Contains(m.Features, f) {
			lack = append(lack, f)
		}
	}
	if r.KVM && !m.kvm() {
		lack = append(lack, kvmText(m.CanKVM))
	}
	if r.GPU != "" && !m.GPU {
		lack = append(lack, "gpu=native ("+r.GPU+")")
	}
	if len(lack) > 0 {
		return "needs " + strings.Join(lack, " and ")
	}
	if len(r.Any) == 0 || slices.ContainsFunc(r.Any, func(a Alternative) bool { return a.met(m) }) {
		return ""
	}
	as := r.possibleAny(m, of, []*Requires{r})
	if len(as) == 0 {
		as = r.Any
	}
	return "needs " + r.anyText(as, m.CanKVM)
}

// Clash says why the feature clashes with m's features by its own Unfit,
// "" if not. ClashWith checks both ways.
func (r *Requires) Clash(m Machine) string {
	if r == nil {
		return ""
	}
	for _, u := range r.Unfit {
		if u.clashes(m) {
			return u.clashText(m)
		}
	}
	return ""
}

// ClashWith says why feature name cannot be turned on beside m's
// features, by its Unfit or theirs; "" if it can.
func ClashWith(name string, m Machine, of Lookup) string {
	on := m
	on.Features = append(slices.DeleteFunc(slices.Clone(m.Features), func(f string) bool { return f == name }), name)
	if r, _ := of(name); r != nil {
		if why := r.Clash(on); why != "" {
			return why
		}
	}
	for _, o := range on.Features {
		r, _ := of(o)
		if o == name || r == nil {
			continue
		}
		for _, u := range r.Unfit {
			if slices.Contains(u.Features, name) && u.clashes(on) {
				// o's why, from name's side: "not with podman on alma8".
				v := u
				v.Features = []string{o}
				return v.clashText(on)
			}
		}
	}
	return ""
}

// Misfit says why the feature cannot be on m, "" if it can: Fits, else
// Clash, else Missing.
func (r *Requires) Misfit(m Machine, of Lookup) string {
	if why := r.Fits(m.Kind, m.Distro); why != "" {
		return why
	}
	if why := r.Clash(m); why != "" {
		return why
	}
	return r.Missing(m, of)
}

// met tells whether m meets a.
func (a Alternative) met(m Machine) bool {
	for _, f := range a.Features {
		if !slices.Contains(m.Features, f) {
			return false
		}
	}
	return !a.KVM || m.kvm()
}

// text is a for a reason: "docker", "build and nested on".
func (a Alternative) text(canKVM bool) string {
	parts := slices.Clone(a.Features)
	if a.KVM {
		parts = append(parts, kvmText(canKVM))
	}
	return strings.Join(parts, " and ")
}

// anyText is the alternatives as for "needs ": "docker or podman, or
// nested on".
func (r *Requires) anyText(as []Alternative, canKVM bool) string {
	var ts []string
	for _, a := range as {
		ts = append(ts, a.text(canKVM))
	}
	if n := len(ts); n > 2 {
		return strings.Join(ts[:n-1], " or ") + ", or " + ts[n-1]
	}
	return strings.Join(ts, " or ")
}

// kvmText is what gives a machine /dev/kvm.
func kvmText(canKVM bool) string {
	if canKVM {
		return "nested on"
	}
	return "a vm with nested on"
}

// Text is r for a list: "vm", "debian,fedora", "vm; debian", "docker",
// "kvm", "docker|podman|kvm" for alternatives, "not container on
// alma8" for an Unfit, "not with docker on alma8" for one with
// features, "" for everywhere.
func (r *Requires) Text() string {
	if r == nil {
		return ""
	}
	var parts []string
	if len(r.Kind) > 0 {
		parts = append(parts, strings.Join(r.Kind, ","))
	}
	if len(r.Linux) > 0 {
		parts = append(parts, strings.Join(r.Linux, ","))
	}
	alt := func(fs []string, kvm bool) string {
		ps := slices.Clone(fs)
		if kvm {
			ps = append(ps, "kvm")
		}
		return strings.Join(ps, "+")
	}
	if t := alt(r.Features, r.KVM); t != "" {
		parts = append(parts, t)
	}
	if r.GPU != "" {
		parts = append(parts, "gpu")
	}
	if len(r.Any) > 0 {
		var ts []string
		for _, a := range r.Any {
			ts = append(ts, alt(a.Features, a.KVM))
		}
		parts = append(parts, strings.Join(ts, "|"))
	}
	for _, u := range r.Unfit {
		t := strings.Join(u.Kind, ",")
		if len(u.Features) > 0 {
			if t != "" {
				t += " "
			}
			t += "with " + strings.Join(u.Features, ",")
		}
		if len(u.Linux) > 0 {
			if t != "" {
				t += " on "
			}
			t += strings.Join(u.Linux, ",")
		}
		parts = append(parts, "not "+t)
	}
	return strings.Join(parts, "; ")
}
