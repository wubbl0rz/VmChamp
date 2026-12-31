package blocks

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A record comes from the netd that handles the machine's traffic: a machine
// that took it over writes what it likes. Untrusted makes one read from its
// file or its socket safe to show and to take a rule from.

// Untrusted cleans e's text for the terminal.
func (e *Event) Untrusted() {
	for _, s := range []*string{&e.Kind, &e.Name, &e.Addr, &e.Carries, &e.RuleText} {
		*s = ui.Clean(*s)
	}
}

// Untrusted cleans t's text for the terminal, drops what only vmchamp sets,
// and the rule line unless it is the one for what t shows: Enter in the
// filter view takes it.
func (t *Target) Untrusted() {
	t.Target, t.RuleText = ui.Clean(t.Target), ui.Clean(t.RuleText)
	t.Kinds = slices.DeleteFunc(t.Kinds, func(k string) bool { return !slices.Contains(Kinds, k) })
	t.Names, t.Group, t.GroupAllow, t.AllowedBy, t.AllowedText, t.Hidden = 0, "", "", 0, "", nil
	if t.Allow != "" && !slices.Contains(suggestions(t.Target), t.Allow) {
		t.Allow = ""
	}
}

// suggestions are the rule lines an Event that shows as target may have.
func suggestions(target string) []string {
	host, port := target, 0
	if h, p, ok := strings.Cut(target, ":"); ok {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return nil
		}
		host, port = h, int(n)
	}
	name, addr := host, ""
	if _, err := netip.ParseAddr(host); err == nil || host == "host" {
		name, addr = "", host
	}
	var out []string
	for _, k := range Kinds {
		for _, c := range []string{"", egress.WhatTLS, egress.WhatHTTP} {
			if s := egress.SuggestCarried(k, name, addr, port, c); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
