package guest

import (
	"fmt"
	"slices"
	"strings"
)

// Requires is where a feature fits (a manifest's "requires"): the
// backends and the Linuxes it can be on, and what else the machine
// must have for it: other features, /dev/kvm, or one of several
// alternatives. An empty list: all of them, nothing. The host checks
// it (setup's features, start); the machine's vmchamp-info only for
// its list of features available (InfoFile's backend and linux).
type Requires struct {
	// Backend are backends by name (RequireBackends).
	Backend []string `json:"backend,omitempty" toml:"backend,omitempty"`
	// Linux are Linuxes by their settings name (debian-oldstable,
	// alma9, cachyos) or a family's (Families: debian, ubuntu, fedora,
	// rhel, arch), which stands for all of its Linuxes ("arch" for
	// CachyOS too).
	Linux []string `json:"linux,omitempty" toml:"linux,omitempty"`
	// Features are other features the machine must have on too.
	Features []string `json:"features,omitempty" toml:"features,omitempty"`
	// KVM: the machine must have /dev/kvm: a vm with nested (a
	// container never has it).
	KVM bool `json:"kvm,omitempty" toml:"kvm,omitempty"`
	// Any are alternatives: one of them met is enough.
	Any []Alternative `json:"any,omitempty" toml:"any,omitempty"`
	// Hint follows the reason a machine does not fit its backend or
	// Linux: what to take instead, say.
	Hint string `json:"hint,omitempty" toml:"hint,omitempty"`
	// Unfit are machines it does not work on although Backend and
	// Linux take them: a backend on certain Linuxes, with why.
	Unfit []Unfit `json:"unfit,omitempty" toml:"unfit,omitempty"`

	// What it needs of a container machine, which denies both
	// otherwise. UserNS: its programs make user namespaces (rootless
	// containers, a browser's sandbox). Setuid: they run a setuid or
	// file-capability helper (newuidmap): without sudo the machine
	// would run with no_new_privs, which ignores both.
	UserNS bool `json:"userns,omitempty" toml:"userns,omitempty"`
	Setuid bool `json:"setuid,omitempty" toml:"setuid,omitempty"`
}

// Alternative is one of Requires.Any: features the machine must have
// on, /dev/kvm (a vm with nested), or both.
type Alternative struct {
	Features []string `json:"features,omitempty" toml:"features,omitempty"`
	KVM      bool     `json:"kvm,omitempty" toml:"kvm,omitempty"`
}

// Unfit is one of Requires.Unfit: machines of one of Backend (none:
// any) with one of Linux (settings names or families; none: any),
// and Why it does not work there.
type Unfit struct {
	Backend []string `json:"backend,omitempty" toml:"backend,omitempty"`
	Linux   []string `json:"linux,omitempty" toml:"linux,omitempty"`
	Why     string   `json:"why" toml:"why"`
}

// takes tells whether u names a machine of backend with the Linux
// distro.
func (u Unfit) takes(backend, distro string) bool {
	return (len(u.Backend) == 0 || slices.Contains(u.Backend, backend)) &&
		(len(u.Linux) == 0 || slices.Contains(u.Linux, distro) || slices.Contains(u.Linux, FamilyOf(distro)))
}

// Machine is what a feature's Requires are checked against: a machine's
// backend, Linux (settings names), nested and the features it has on.
type Machine struct {
	Backend, Distro string
	Nested          bool
	Features        []string
}

// kvm tells whether m has /dev/kvm: a vm with nested.
func (m Machine) kvm() bool { return m.Backend == backendVM && m.Nested }

// The backends Requires.Backend names: engine.BackendVM (the one with
// /dev/kvm, nested) and engine.BackendDocker.
const (
	backendVM     = "vm"
	backendDocker = "docker"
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

// Needs tells what the features names of cat (missing ones: nothing)
// need of a container machine: user namespaces, setuid helpers.
func Needs(cat map[string]*Feature, names []string) (userns, setuid bool) {
	for _, n := range names {
		if f := cat[n]; f != nil && f.Requires != nil {
			userns = userns || f.Requires.UserNS
			setuid = setuid || f.Requires.Setuid
		}
	}
	return userns, setuid
}

// RequireBackends are the backends Requires.Backend may name: those of
// the settings (engine.Backends).
var RequireBackends = []string{backendVM, backendDocker}

// check is an error for a name r does not know, or a need it cannot
// mean (itself, an empty alternative).
func (r *Requires) check(name string) error {
	if r == nil {
		return nil
	}
	for _, b := range r.Backend {
		if !slices.Contains(RequireBackends, b) {
			return fmt.Errorf("feature %s: requires: backend %q: want one of %s", name, b, strings.Join(RequireBackends, ", "))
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
		for _, b := range u.Backend {
			if !slices.Contains(RequireBackends, b) {
				return fmt.Errorf("feature %s: requires: unfit[%d]: backend %q: want one of %s", name, i, b, strings.Join(RequireBackends, ", "))
			}
		}
		for _, l := range u.Linux {
			if !knownLinux(l) {
				return fmt.Errorf("feature %s: requires: unfit[%d]: linux %q: want a family (%s) or a Linux by its settings name", name, i, l, strings.Join(familyNames(), ", "))
			}
		}
		switch {
		case len(u.Backend) == 0 && len(u.Linux) == 0:
			return fmt.Errorf("feature %s: requires: unfit[%d]: names no machine: want backend or linux", name, i)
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

// Fits says why a machine of backend with the Linux distro (settings
// names) cannot have the feature, "" if it can: "vm only", "only on
// debian, ubuntu", the Hint after a colon, an Unfit's why ("not on
// docker with alma8: …"). nil fits everywhere. Only
// backend and Linux: Possible and Missing say the rest.
func (r *Requires) Fits(backend, distro string) string {
	if r == nil {
		return ""
	}
	var why string
	switch {
	case len(r.Backend) > 0 && !slices.Contains(r.Backend, backend):
		why = strings.Join(r.Backend, " or ") + " only"
	case len(r.Linux) > 0 && !slices.Contains(r.Linux, distro) && !slices.Contains(r.Linux, FamilyOf(distro)):
		why = "only on " + strings.Join(r.Linux, ", ")
	default:
		for _, u := range r.Unfit {
			if u.takes(backend, distro) {
				return "not on " + backend + " with " + distro + ": " + u.Why
			}
		}
		return ""
	}
	if r.Hint != "" {
		why += ": " + r.Hint
	}
	return why
}

// Possible says why the feature can never be on a machine of backend
// with the Linux distro, whatever its other features and nested are,
// "" if some choice of them makes it fit: Fits, or a need nothing
// there meets ("needs docker (vm only: …)", "needs a vm with nested").
// of looks up the features it needs.
func (r *Requires) Possible(backend, distro string, of Lookup) string {
	return r.possible(backend, distro, of, nil)
}

func (r *Requires) possible(backend, distro string, of Lookup, seen []*Requires) string {
	if r == nil {
		return ""
	}
	if why := r.Fits(backend, distro); why != "" {
		return why
	}
	if slices.Contains(seen, r) {
		return "" // a cycle: what it needs is checked on its way in
	}
	seen = append(seen, r)
	if why := featuresPossible(r.Features, backend, distro, of, seen); why != "" {
		return why
	}
	if r.KVM && backend != backendVM {
		return "needs " + kvmText(backend)
	}
	if len(r.Any) > 0 && len(r.possibleAny(backend, distro, of, seen)) == 0 {
		return "needs " + r.anyText(r.Any, backend)
	}
	return ""
}

// featuresPossible says why one of the features fs can never be on
// such a machine: "needs docker (vm only)", "needs x (no such
// feature)".
func featuresPossible(fs []string, backend, distro string, of Lookup, seen []*Requires) string {
	for _, f := range fs {
		fr, ok := of(f)
		if !ok {
			return "needs " + f + " (no such feature)"
		}
		if why := fr.possible(backend, distro, of, seen); why != "" {
			return "needs " + f + " (" + why + ")"
		}
	}
	return ""
}

// possibleAny are the alternatives of r.Any that some choice of
// features and nested meets on such a machine.
func (r *Requires) possibleAny(backend, distro string, of Lookup, seen []*Requires) []Alternative {
	var as []Alternative
	for _, a := range r.Any {
		if a.KVM && backend != backendVM {
			continue
		}
		if featuresPossible(a.Features, backend, distro, of, seen) != "" {
			continue
		}
		as = append(as, a)
	}
	return as
}

// Missing says what m lacks of what the feature needs beyond its
// backend and Linux (Fits): "needs docker", "needs nested", "needs
// docker or podman, or nested"; "" if nothing. Of the alternatives
// (Any) it names those a machine of m's backend and Linux can have;
// of looks them up.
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
		lack = append(lack, kvmText(m.Backend))
	}
	if len(lack) > 0 {
		return "needs " + strings.Join(lack, " and ")
	}
	if len(r.Any) == 0 || slices.ContainsFunc(r.Any, func(a Alternative) bool { return a.met(m) }) {
		return ""
	}
	as := r.possibleAny(m.Backend, m.Distro, of, []*Requires{r})
	if len(as) == 0 {
		as = r.Any
	}
	return "needs " + r.anyText(as, m.Backend)
}

// Misfit says why the feature cannot be on m, "" if it can: Fits, else
// Missing.
func (r *Requires) Misfit(m Machine, of Lookup) string {
	if why := r.Fits(m.Backend, m.Distro); why != "" {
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

// text is a for a reason on backend: "docker", "build and nested".
func (a Alternative) text(backend string) string {
	parts := slices.Clone(a.Features)
	if a.KVM {
		parts = append(parts, kvmText(backend))
	}
	return strings.Join(parts, " and ")
}

// anyText is the alternatives as for "needs ": "docker or podman, or
// nested".
func (r *Requires) anyText(as []Alternative, backend string) string {
	var ts []string
	for _, a := range as {
		ts = append(ts, a.text(backend))
	}
	if n := len(ts); n > 2 {
		return strings.Join(ts[:n-1], " or ") + ", or " + ts[n-1]
	}
	return strings.Join(ts, " or ")
}

// kvmText is what gives a machine of backend /dev/kvm.
func kvmText(backend string) string {
	if backend == backendVM {
		return "nested"
	}
	return "a vm with nested"
}

// Text is r for a list: "vm", "debian,fedora", "vm; debian", "docker",
// "kvm", "docker|podman|kvm" for alternatives, "not docker on alma8"
// for an Unfit, "" for everywhere.
func (r *Requires) Text() string {
	if r == nil {
		return ""
	}
	var parts []string
	if len(r.Backend) > 0 {
		parts = append(parts, strings.Join(r.Backend, ","))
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
	if len(r.Any) > 0 {
		var ts []string
		for _, a := range r.Any {
			ts = append(ts, alt(a.Features, a.KVM))
		}
		parts = append(parts, strings.Join(ts, "|"))
	}
	for _, u := range r.Unfit {
		t := strings.Join(u.Backend, ",")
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
