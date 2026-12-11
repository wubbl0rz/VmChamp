package egress

import (
	"fmt"
	"strings"
)

// wideGroups are vmchamp's groups a machine may never ask for (askrule),
// whatever a group of that name holds: addresses beyond a few names.
var wideGroups = map[string]bool{
	"@internet": true, "@lan": true, "@host": true, "@private": true,
	"@metadata": true, "@cgnat": true, "@link-local": true,
	"@loopback": true, "@multicast": true,
}

// Wide tells why r is too wide for a machine to ask for (vmchamp-info
// filter ask), "" when it is narrow: an allow of a name, of *.name with
// at least two labels in name (*.example.com, not *.com), or of a group
// of names, each of them such, that is none of vmchamp's wide groups
// (@internet, @lan, @host, ...) and can be used. Never a deny, *, a
// network or an address group: a machine is not trusted, it asks only
// for what a person can see at a glance.
func (r *Rule) Wide() string {
	switch {
	case !r.Allow:
		return "only allow rules can be asked for"
	case r.Target == "*":
		return "* (any name) is too wide to ask for"
	case strings.HasPrefix(r.Target, "@") && wideGroups[r.Target]:
		return r.Target + " is too wide to ask for: ask for the names you need"
	case r.tgt.net.IsValid():
		return "a network or address is too wide to ask for: ask for the names you need"
	}
	if g := r.tgt.group; g != nil {
		switch {
		case g.Kind != GroupName:
			return fmt.Sprintf("%s holds %s, not names: ask for the names you need", r.Target, g.Kind)
		case g.broken != "":
			return fmt.Sprintf("%s cannot be used (%s)", r.Target, g.broken)
		}
		for _, p := range g.names {
			if w := patWide(p); w != "" {
				return fmt.Sprintf("%s holds %s", r.Target, w)
			}
		}
		return ""
	}
	if !r.tgt.isName() {
		return "only names and groups of names can be asked for"
	}
	return patWide(r.tgt.pat)
}

// patWide tells why the name pattern p is too wide, "" if it is not.
func patWide(p namePat) string {
	switch {
	case p.any:
		return "* (any name), too wide to ask for"
	case p.wild && !strings.Contains(p.name, "."):
		return fmt.Sprintf("%s (every name under .%s), too wide to ask for", p, p.name)
	}
	return ""
}
