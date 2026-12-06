package egress

// What a group of vmchamp's that one of the user's hides would have
// done: vmchamp filter test warns when it would have taken a target in
// a rule that names it, though the user's does not.

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

// HiddenTake is a rule naming a hidden group that, with vmchamp's group
// in place of the user's, would decide Target before the rule that does
// (or before none deciding it).
type HiddenTake struct {
	Hidden
	Rule   Rule   // the rule that would take it (with vmchamp's group)
	Target string // the target in words: its name, else its address
}

// String is the warning: "@github: vmchamp's @github would take
// github.com in rule 3, but yours (the global groups) hides it; rename
// yours to use vmchamp's".
func (t HiddenTake) String() string {
	return fmt.Sprintf("%s: %s %s would take %s in %s, but yours (%s) hides it; rename yours to use %s",
		t.By.Name, whose(t.Group), t.Group.Name, t.Target, t.Rule.Label(), originText(t.By.Origin, t.By.Line), whose(t.Group))
}

// HiddenTakes are the rules that would decide q with a hidden group of
// vmchamp's in place of the user's of its name, where that differs from
// the rule that decides q now (Explain): the rule names the group, and
// vmchamp's takes q in it. lan: @lan, as Explain.
func (rs *Rules) HiddenTakes(q Query, lan []netip.Prefix) []HiddenTake {
	hs := rs.Hidden()
	if len(hs) == 0 {
		return nil
	}
	e := rs.Explain(q, lan)
	target := q.Name
	if target == "" && q.Addr.IsValid() {
		target = q.Addr.String()
	}
	var out []HiddenTake
	for _, h := range hs {
		a := rs.unhidden(h).Explain(q, lan)
		if a.Rule == nil || a.Broken || (a.Rule.Target != h.Group.Name && a.Rule.Ports != h.Group.Name) {
			continue
		}
		if e.Rule != nil && e.Rule.Ref() == a.Rule.Ref() {
			continue // the same rule decides: the user's group took it too
		}
		out = append(out, HiddenTake{Hidden: h, Rule: *a.Rule, Target: target})
	}
	return out
}

// unhidden is rs with vmchamp's group of h in place of the user's that
// hides it, the rules read again with it.
func (rs *Rules) unhidden(h Hidden) *Rules {
	gs := &groupSet{byName: maps.Clone(rs.groups.byName), failed: rs.groups.failed}
	rg, _ := compileGroup(h.Group, nil, nil, nil)
	gs.byName[h.Group.Name] = rg
	again := func(in []Rule) []Rule {
		out := make([]Rule, 0, len(in))
		for _, r := range in {
			n, err := parseRule(strings.Fields(r.Text), gs)
			if err != nil {
				n = r // as it was: vmchamp's group does not fit it
			}
			n.Line, n.Num, n.Timed, n.Until = r.Line, r.Num, r.Timed, r.Until
			out = append(out, n)
		}
		return out
	}
	c := &Rules{groups: gs, revs: rs.revs, rules: again(rs.rules), timed: again(rs.timed)}
	if rs.act != nil {
		c.act = append(slices.Clone(c.timed), c.rules...)
	}
	return c
}
