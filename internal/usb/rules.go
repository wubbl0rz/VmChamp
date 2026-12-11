package usb

import (
	"slices"
	"strings"
)

// A Given is an entry of RuleFile: the udev rule that lets a host user
// use a device (Spec). In the file each is a comment line
// "# vmchamp USER SPEC" and the rule below it.
type Given struct {
	User string
	Spec Spec
	Rule string
}

const (
	givenMark  = "# vmchamp "
	rulesTitle = "# vmchamp: USB access rules, one per device a project picks (vmchamp setup).\n" +
		"# vmchamp writes this file after asking; vmchamp self repair removes the\n" +
		"# rules no project uses any more.\n"
)

// ParseRules reads RuleFile's content: its entries, and the lines that
// are none (kept as they are, at the end).
func ParseRules(content string) (gs []Given, other []string) {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if rest, ok := strings.CutPrefix(l, givenMark); ok {
			user, spec, _ := strings.Cut(rest, " ")
			sp, err := ParseSpec(spec)
			if err == nil && plainName(user) && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" && !strings.HasPrefix(lines[i+1], "#") {
				gs = append(gs, Given{User: user, Spec: sp, Rule: lines[i+1]})
				i++
			}
			continue // vmchamp's mark without its rule: dropped, never kept as another line
		}
		if l == "" || slices.Contains(strings.Split(rulesTitle, "\n"), l) {
			continue
		}
		other = append(other, l)
	}
	return gs, other
}

// FormatRules is RuleFile's content with gs and other.
func FormatRules(gs []Given, other []string) string {
	var b strings.Builder
	b.WriteString(rulesTitle)
	for _, g := range gs {
		b.WriteString("\n" + givenMark + g.User + " " + g.Spec.String() + "\n" + g.Rule + "\n")
	}
	if len(other) > 0 {
		b.WriteString("\n" + strings.Join(other, "\n") + "\n")
	}
	return b.String()
}

// SpecRule is the udev rule that lets user use the devices sp names
// (UdevRule).
func SpecRule(sp Spec, user string) string {
	return UdevRule(Device{Vendor: sp.Vendor, Product: sp.Product, Serial: sp.Serial}, user)
}

// UpdateRules is content with an entry for user for each of add (unless
// there is one), and without user's entries keep says no to. Other
// users' entries stay. changed: the content differs.
func UpdateRules(content, user string, add []Spec, keep func(Spec) bool) (out string, added, removed []Spec, changed bool) {
	gs, other := ParseRules(content)
	if !plainName(user) {
		return content, nil, nil, false
	}
	gs = slices.DeleteFunc(gs, func(g Given) bool {
		if g.User == user && !keep(g.Spec) {
			removed = append(removed, g.Spec)
			return true
		}
		return false
	})
	for _, sp := range add {
		if slices.ContainsFunc(gs, func(g Given) bool { return g.User == user && g.Spec == sp }) {
			continue
		}
		gs = append(gs, Given{User: user, Spec: sp, Rule: SpecRule(sp, user)})
		added = append(added, sp)
	}
	if len(added) == 0 && len(removed) == 0 {
		return content, nil, nil, false
	}
	return FormatRules(gs, other), added, removed, true
}

// UnusedRules are user's entries of content whose device is not in
// named (no saved project picks it), each once.
func UnusedRules(content, user string, named []Spec) []Spec {
	gs, _ := ParseRules(content)
	var un []Spec
	for _, g := range gs {
		if g.User == user && !slices.Contains(named, g.Spec) && !slices.Contains(un, g.Spec) {
			un = append(un, g.Spec)
		}
	}
	return un
}

// NoRules tells whether content holds nothing but RuleFile's title:
// then the file goes.
func NoRules(content string) bool {
	gs, other := ParseRules(content)
	return len(gs) == 0 && len(other) == 0
}
