package egress

import (
	"fmt"
	"strings"
)

// Suggestion is a rule a new rules file suggests, commented out.
type Suggestion struct {
	Rule string // the rule line, without a comment
	Why  string // what it is for, its comment
	From string // whose: "feature docker"; "": vmchamp's (the distro's)
}

// TemplateInfo is what Template needs of a machine.
type TemplateInfo struct {
	// Groups are vmchamp's groups to list (ShippedGroups); nil: the fixed
	// ones.
	Groups []Group
	// Distro is the machine's distro group, without @ ("debian"): its
	// lines are suggested; "": none.
	Distro string
	// Suggest are the features' suggestions (manifest filter.suggest).
	Suggest []Suggestion
}

// templateHead is the start of every new rules file.
const templateHead = `# What this project's machine may reach in network mode filtered.
# One rule per line, the first that matches decides, nothing matched is
# denied: empty, nothing is reachable. Changes apply at once, to new
# connections. # starts a comment, also after a rule.
#
#   allow|deny ip/tcp|ip/udp|ip/icmp <target>:<ports>   by address
#   allow|deny name/https|name/http <target>:<ports>    by name
#
# ip/ goes by the destination address. Target: a network with its
# prefix (8.8.8.8/32, 0.0.0.0/0), an address group, or a name: then the
# addresses netd's DNS gave out for it (nothing checks what answers
# there: a CDN serves many).
# name/https checks the TLS server name of a connection, name/http its
# HTTP Host. Target: a name, *.name (its subdomains, not the name), *
# (any name) or a name group.
# Ports: 443, 8000-8100 or a port group; ip/icmp has none. Every name a
# rule allows resolves through the machine's DNS (netd's), others not.
#
# A group, used left of the : (addresses, names) or right of it (ports):
#   group @office
#     include 10.10.0.0/16
#     exclude 10.10.5.0/24
# all includes first, then what is excluded; a blank line ends it.
#
# Examples:
#   allow name/https github.com:@https     # HTTPS to github.com
#   allow ip/tcp github.com:@ssh           # ssh to github.com's addresses
#   allow ip/tcp @host:5432                # a database on the host
#   deny ip/tcp @lan:@allports             # nothing on the host's networks
#   allow ip/tcp @internet:@allports       # the rest of the internet
#`

// Template is what a new rules file starts as: only comments, the
// syntax in short, vmchamp's groups, and suggestions for the machine
// (its distro's mirrors, its features'), commented out: nothing is
// allowed until a line is used.
func Template(t TemplateInfo) string {
	gs := t.Groups
	if gs == nil {
		gs = ShippedGroups(nil, "")
	}
	var b strings.Builder
	b.WriteString(templateHead + "\n# vmchamp's groups (vmchamp filter groups shows them):\n")
	for _, k := range []GroupKind{GroupPort, GroupAddr, GroupName} {
		for _, g := range gs {
			if g.Kind != k {
				continue
			}
			what := g.Note
			if k == GroupPort {
				what = strings.Join(g.Include, ", ")
			}
			for i, l := range wrapWords(what, 80-len("#   ")-15) {
				name := g.Name
				if i > 0 {
					name = ""
				}
				fmt.Fprintf(&b, "#   %-14s %s\n", name, l)
			}
		}
	}
	var sug []Suggestion
	if t.Distro != "" {
		sug = append(sug,
			Suggestion{Rule: fmt.Sprintf("allow name/http @%s:@http", t.Distro), Why: "the package manager, over http"},
			Suggestion{Rule: fmt.Sprintf("allow name/https @%s:@https", t.Distro), Why: "the package manager, over https"})
	}
	sug = append(sug, t.Suggest...)
	if len(sug) > 0 {
		b.WriteString("#\n# Suggested for this machine: remove the # of a line to use it.\n")
		width := 0
		for _, s := range sug {
			width = max(width, len(s.Rule))
		}
		for _, s := range sug {
			why := s.Why
			if s.From != "" {
				why = s.From + ": " + why
			}
			line := "# " + s.Rule
			if why != "" {
				line = fmt.Sprintf("# %-*s  # %s", width, s.Rule, why)
			}
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// wrapWords cuts s into lines of at most n bytes, between words (a
// longer word stays whole on a line of its own).
func wrapWords(s string, n int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		if cur != "" && len(cur)+1+len(w) > n {
			lines = append(lines, cur)
			cur = ""
		}
		if cur != "" {
			cur += " "
		}
		cur += w
	}
	return append(lines, cur)
}
