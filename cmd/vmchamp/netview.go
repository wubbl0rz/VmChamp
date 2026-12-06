package main

// The host side of vmchamp-info filter: the bridge's net requests
// (bridge.Config.Net). The machine asks, the host computes the view with
// the code of vmchamp filter (ruleWords, Explain, the groups, the record
// of blocks) and answers with JSON (package guest's NetRules, NetTest,
// NetBlocked). Only reads: nothing of it changes rules, groups or the
// record. No comment of the rules file reaches the machine: only the
// rules' normalised texts, the groups' entries and texts made here.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// maxNetBlocked is the most blocked targets a view holds; maxGroupText
// the longest content of a group in it.
const maxNetBlocked, maxGroupText = 30, 300

// netAnswer answers the net request req of p's machine with JSON.
func netAnswer(ctx context.Context, p *project.Project, req bridge.Request) (string, error) {
	var v any
	var err error
	switch req.Net {
	case bridge.NetRules:
		v, err = netRulesView(ctx, p)
	case bridge.NetBlocked:
		v, err = netBlockedView(ctx, p, time.Now())
	case bridge.NetTest:
		v, err = netTestView(ctx, p, req.Target, req.Proto == "udp")
	default:
		return "", fmt.Errorf("no view %q", req.Net)
	}
	if err != nil {
		return "", err
	}
	forMachine(v)
	b, err := json.Marshal(v)
	return string(b), err
}

// forMachine takes the host's paths and user name out of the texts of
// view v that can hold an error of a file (audit B8): its warnings and
// broken rules.
func forMachine(v any) {
	clean := func(ws []string) {
		for i, w := range ws {
			ws[i] = bridge.ForMachine(w)
		}
	}
	switch v := v.(type) {
	case *guest.NetRules:
		clean(v.Warnings)
	case *guest.NetBlocked:
		clean(v.Warnings)
	case *guest.NetTest:
		clean(v.Warnings)
		for i := range v.Answers {
			v.Answers[i].Broken = bridge.ForMachine(v.Answers[i].Broken)
		}
	}
}

// netRule is r as the machine sees it.
func netRule(rs *egress.Rules, r egress.Rule) *guest.NetRule {
	nr := &guest.NetRule{Num: r.Num, Text: r.Text, Words: ruleWords(rs, r)}
	if r.Timed > 0 {
		nr.Timed, nr.Until = r.Ref(), r.Until
	}
	return nr
}

// netRulesView is p's rules for vmchamp-info filter: each rule's text
// and words, the groups they use, and the warnings that matter in the
// machine.
func netRulesView(ctx context.Context, p *project.Project) (*guest.NetRules, error) {
	_, _, rs, errs, err := projectRules(p)
	if err != nil {
		return nil, err
	}
	v := &guest.NetRules{Network: projectNetwork(p), Rules: []guest.NetRule{}}
	for _, r := range rs.List() {
		v.Rules = append(v.Rules, *netRule(rs, r))
	}
	for _, r := range rs.Timed() {
		v.Timed = append(v.Timed, *netRule(rs, r))
	}
	v.Groups = netGroups(rs, netd.HostNetworks())
	v.Warnings = append(ruleWarnings(ctx, p, rs, errs), hiddenWarnings(rs, 0)...)
	_, terrs := rs.WithTimed(projectTimed(p), timedNow())
	for _, e := range terrs {
		v.Warnings = append(v.Warnings, e.Error()+": it opens nothing")
	}
	return v, nil
}

// netGroups are the groups rs's rules use, each with what it holds in
// short; not vmchamp's port groups (@https), which the rules' words
// say.
func netGroups(rs *egress.Rules, lan []netip.Prefix) []guest.NetGroup {
	var names []string
	for _, r := range append(rs.List(), rs.Timed()...) {
		for _, n := range []string{r.Target, r.Ports} {
			if strings.HasPrefix(n, "@") && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	var out []guest.NetGroup
	for _, n := range names {
		g, broken, ok := rs.Group(n)
		if !ok {
			out = append(out, guest.NetGroup{Name: n, Content: "defined nowhere"})
			continue
		}
		if g.Origin == egress.OriginShipped && g.Kind == egress.GroupPort && broken == "" {
			continue // said in words with each rule
		}
		content := groupShort(g)
		if g.Dynamic {
			c, _ := rs.Content(n, lan)
			content = "now: " + cmp.Or(strings.Join(c, ", "), "nothing")
		}
		if broken != "" {
			content += "; cannot be used: " + broken
		}
		if len(content) > maxGroupText {
			content = content[:maxGroupText] + "…"
		}
		out = append(out, guest.NetGroup{Name: n, Kind: groupKindWords(g), Origin: originWords(g), Content: content})
	}
	return out
}

// ruleWarnings are the warnings of p's rules that matter in the
// machine: the errors (without comments: a LineError has the line's
// text without its comment) and what netd goes by meanwhile, and rules
// whose group cannot be used. The groups of vmchamp's that the user's
// hide (hiddenWarnings) the rules and test views add, as filter and
// filter test say them.
func ruleWarnings(ctx context.Context, p *project.Project, rs *egress.Rules, errs []error) []string {
	var out []string
	if len(errs) > 0 {
		lines, global, others := ruleErrors(errs)
		got := netdFiles(ctx, p)
		for _, e := range lines {
			out = append(out, e.Error())
		}
		if len(lines) > 0 {
			out = append(out, "the rules file has errors: "+keepsWords("rules", got))
		}
		if global != nil {
			out = append(out, "the global groups file has errors: "+keepsWords("groups", got))
		}
		for _, e := range others {
			var gfe *egress.GroupsFileError
			if errors.As(e, &gfe) {
				out = append(out, gfe.What+" has errors: a rule with a group of it is broken until it reads")
				continue
			}
			out = append(out, e.Error()+": a rule with a group of it is broken until it reads")
		}
	}
	for _, r := range rs.List() {
		if b := r.Broken(); b != "" && b != egress.BrokenByErrors {
			out = append(out, fmt.Sprintf("rule %d (%s): %s", r.Num, r.Text, b))
		}
	}
	return out
}

// netTestView is vmchamp filter test of target for the machine: each
// answer with the rule to ask for when denied. A target testQuery
// cannot read is an error.
func netTestView(ctx context.Context, p *project.Project, target string, udp bool) (*guest.NetTest, error) {
	q, err := testQuery(target, udp)
	if err != nil {
		return nil, err
	}
	_, _, rs, errs, err := projectRules(p)
	if err != nil {
		return nil, err
	}
	lan := netd.HostNetworks()
	e, alts, allowed := testAnswers(rs, q, lan)
	v := &guest.NetTest{Target: target, Query: queryWords(q), Allowed: allowed, Network: projectNetwork(p)}
	if len(alts) == 0 {
		v.Answers = []guest.NetAnswer{netTestAnswer(rs, q, e)}
	} else {
		v.Query = fmt.Sprintf("%s to %s:%d", q.Proto, q.Name, q.Port)
		for _, a := range alts {
			ans := netTestAnswer(rs, a, rs.Explain(a, lan))
			ans.Carries = carriesWords(a)
			v.Answers = append(v.Answers, ans)
		}
		ans := netTestAnswer(rs, q, e)
		ans.Carries = carriesWords(q)
		v.Answers = append(v.Answers, ans)
	}
	if lines, _, _ := ruleErrors(errs); len(lines) > 0 {
		v.Warnings = append(v.Warnings, "this is the answer of the rules file as it is now, without its lines with errors")
	}
	v.Warnings = append(v.Warnings, ruleWarnings(ctx, p, rs, errs)...)
	if e.Rule != nil && e.Rule.Timed == 0 {
		// The deciding rule's group hides one of vmchamp's, as filter
		// test says.
		v.Warnings = append(v.Warnings, hiddenWarnings(rs, e.Rule.Num)...)
	}
	v.Warnings = append(v.Warnings, hiddenTakes(rs, lan, append(alts, q)...)...)
	return v, nil
}

// netTestAnswer is the answer e of rs for q.
func netTestAnswer(rs *egress.Rules, q egress.Query, e egress.Explanation) guest.NetAnswer {
	a := guest.NetAnswer{Allowed: e.Allowed, Broken: ""}
	for _, x := range e.Excluded {
		a.Excluded = append(a.Excluded, fmt.Sprintf("%s (%s) would take it by %s, but exclude %s takes it out", x.Rule.Label(), x.Rule.Text, entryWords(x.Rule, x.Entry), x.Exclude))
	}
	if e.Rule != nil {
		a.Rule = netRule(rs, *e.Rule)
		if e.Broken {
			a.Broken = e.Rule.Broken()
		}
		if e.Entry != "" {
			a.Entry = entryWords(*e.Rule, e.Entry)
		}
	}
	if e.Allowed {
		return a
	}
	a.NoDNS = q.Name != "" && !e.Resolves
	if sug := testSuggestion(q); sug != "" {
		a.Ask = sug
		a.Group, a.AskGroup = groupSuggestion(rs, q.Name, sug)
		if e.Rule != nil {
			a.Above = e.Rule.Num
		}
	}
	return a
}

// netBlockedView is p's record of blocks for the machine, as vmchamp
// filter blocked lists it: those still refused first, with the rule to
// ask for, then those allowed by now; at most maxNetBlocked.
func netBlockedView(ctx context.Context, p *project.Project, now time.Time) (*guest.NetBlocked, error) {
	src, err := blockedSourceOf(ctx, p)
	if err != nil {
		return nil, err
	}
	st, live, err := src.state(ctx)
	if err != nil {
		return nil, err
	}
	_, b, _ := readRulesFile(p)
	rs, errs := parseRules(p, b)
	ts := blockedList(rs, st, blocks.View{Offers: true}, now, nil)
	v := &guest.NetBlocked{Network: projectNetwork(p), Live: live, Targets: []guest.NetBlock{}}
	if len(ts) > maxNetBlocked {
		v.More, ts = len(ts)-maxNetBlocked, ts[:maxNetBlocked]
	}
	for _, t := range ts {
		nb := guest.NetBlock{Target: t.Target, Kinds: t.Kinds, Count: t.Count, Last: t.Last, Ask: t.Allow, Names: t.Names, Group: t.Group, AskGroup: t.GroupAllow}
		if t.Rule != 0 {
			nb.DeniedBy = &guest.NetRule{Num: t.Rule, Text: t.RuleText}
		}
		if t.AllowedNow() {
			nb.AllowedBy = &guest.NetRule{Num: t.AllowedBy, Text: t.AllowedText, Timed: t.AllowedTimed, Until: t.AllowedUntil}
		}
		v.Targets = append(v.Targets, nb)
	}
	v.Warnings = append(ruleWarnings(ctx, p, rs, errs), blockedHidden(ts)...)
	return v, nil
}
