package main

// Rules and groups in words, for filter, filter groups and filter test.

import (
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// ruleWords: "HTTPS to github.com (name checked)".
func ruleWords(rs *egress.Rules, r egress.Rule) string {
	tgt := targetWords(rs, r)
	var s string
	switch {
	case r.Kind == egress.KindName && r.Proto == egress.HTTPS:
		s = "HTTPS to " + tgt + portWords(rs, r, "443") + " (name checked)"
	case r.Kind == egress.KindName:
		s = "plain HTTP to " + tgt + portWords(rs, r, "80") + " (name checked)"
	case r.Proto == egress.ICMP:
		s = "ping (icmp) to " + tgt
	default:
		s = r.Proto.String() + " to " + tgt + portWords(rs, r, "")
		if r.Proto == egress.TCP && r.Kind == egress.KindIP && !strings.HasPrefix(r.Target, "@") && !isNetwork(r.Target) {
			s += " (no name check: whatever answers there)"
		}
	}
	if !r.Allow {
		s = "no " + s
	}
	switch r.Broken() {
	case "":
	case egress.BrokenByErrors:
		s += ", its group's file has errors (see below)"
	default:
		s += ", its group cannot be used (see below)"
	}
	return s
}

func isNetwork(t string) bool {
	return strings.Contains(t, "/")
}

func targetWords(rs *egress.Rules, r egress.Rule) string {
	t := r.Target
	byAddr := r.Kind == egress.KindIP
	switch {
	case t == "0.0.0.0/0":
		return "every address"
	case strings.HasSuffix(t, "/32"):
		return strings.TrimSuffix(t, "/32")
	case isNetwork(t):
		return "the network " + t
	case t == "*":
		return "any name"
	case t == "@host":
		return "the host's 127.0.0.1 (@host)"
	case t == "@lan":
		return "the host's networks (@lan)"
	case t == "@internet":
		return "the internet (@internet)"
	case strings.HasPrefix(t, "@"):
		g, _, ok := rs.Group(t)
		switch {
		case ok && g.Kind == egress.GroupAddr:
			return "the addresses of " + t
		case byAddr:
			return "the addresses netd hands out for the names of " + t
		}
		return "the names of " + t
	}
	what := t
	if d, ok := strings.CutPrefix(t, "*."); ok {
		what = "the subdomains of " + d + ", not " + d + " itself"
	}
	if byAddr {
		return "the addresses netd hands out for " + what
	}
	return what
}

// portWords: " on port 22"; "" for icmp and for def, the protocol's own port.
func portWords(rs *egress.Rules, r egress.Rule, def string) string {
	if r.Proto == egress.ICMP {
		return ""
	}
	ps := []string{r.Ports}
	if strings.HasPrefix(r.Ports, "@") {
		if c, ok := rs.Content(r.Ports, nil); ok {
			ps = c
		}
	}
	switch {
	case len(ps) == 1 && ps[0] == def:
		return ""
	case len(ps) == 1 && ps[0] == "1-65535":
		return " on any port"
	case len(ps) == 1 && !strings.Contains(ps[0], "-"):
		return " on port " + ps[0]
	}
	return " on ports " + strings.Join(ps, ", ")
}

func groupKindWords(g egress.Group) string {
	if g.Dynamic {
		return "addresses (dynamic)"
	}
	return g.Kind.String()
}

// originWords: "vmchamp", "global", "feature docker".
func originWords(g egress.Group) string {
	return g.Origin
}

// groupUsers are the rules using the group as target or ports.
func groupUsers(rs *egress.Rules, name string) []egress.Rule {
	var us []egress.Rule
	for _, r := range rs.List() {
		if r.Target == name || r.Ports == name {
			us = append(us, r)
		}
	}
	return us
}
