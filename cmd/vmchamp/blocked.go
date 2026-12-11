package main

// vmchamp filter blocked and unattended blocked: what network mode filtered
// refused (package blocks), with the rule that would allow each. Read live
// from netd's control socket, else from the file netd saves (polled for
// --follow).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

type blockedOpts struct {
	view   blocks.View
	text   string // a fuzzy filter of the targets
	follow bool
	clear  bool
}

// blockedSource is the running netd's control socket (ctl, "" if none),
// else the saved file.
type blockedSource struct {
	ctl, file string
}

// blockedPoll is how often a --follow without netd looks at the file.
var blockedPoll = 250 * time.Millisecond

func blockedSourceOf(ctx context.Context, p *project.Project) (blockedSource, error) {
	file, err := p.BlockedFile()
	if err != nil {
		return blockedSource{}, err
	}
	return blockedSource{file: file, ctl: netdControl(ctx, p)}, nil
}

// netdControl is the control socket of p's running netd, or ""; a var for
// tests.
var netdControl = func(ctx context.Context, p *project.Project) string {
	m, err := ownVM(ctx, p, io.Discard)
	if err != nil || m == nil || !m.Running() {
		return ""
	}
	ctl, err := engine.NetdControl(ctx, m)
	if err != nil || ctl == "" {
		return ""
	}
	if _, err := os.Stat(ctl); err != nil {
		return ""
	}
	return ctl
}

// state reads the record, from netd if it answers.
func (s blockedSource) state(ctx context.Context) (st *blocks.State, live bool, err error) {
	if s.ctl != "" {
		if st, err := netd.Blocked(ctx, s.ctl); err == nil {
			return st, true, nil
		}
	}
	st, err = blocks.Load(s.file)
	return st, false, err
}

// follow returns the record and streams its changes until ctx ends, from
// netd or by polling the file.
func (s blockedSource) follow(ctx context.Context) (*blocks.State, <-chan blocks.Msg, error) {
	if s.ctl != "" {
		if st, ch, err := netd.FollowBlocked(ctx, s.ctl); err == nil {
			return st, ch, nil
		}
	}
	st, err := blocks.Load(s.file)
	if err != nil {
		return nil, nil, err
	}
	ch := make(chan blocks.Msg, 64)
	go func() {
		defer close(ch)
		seen := lastEvent(st)
		had := len(st.Targets) > 0
		t := time.NewTicker(blockedPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			now, err := blocks.Load(s.file)
			if err != nil {
				continue
			}
			var msgs []blocks.Msg
			if had && len(now.Targets) == 0 || lastEvent(now).Before(seen) {
				msgs = append(msgs, blocks.Msg{Clear: true})
				seen = time.Time{}
			}
			had = len(now.Targets) > 0
			for i := range now.Events {
				if e := now.Events[i]; e.Time.After(seen) {
					msgs = append(msgs, blocks.Msg{Event: &e})
				}
			}
			if l := lastEvent(now); l.After(seen) {
				seen = l
			}
			for _, m := range msgs {
				select {
				case ch <- m:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return st, ch, nil
}

func lastEvent(s *blocks.State) time.Time {
	var t time.Time
	for _, e := range s.Events {
		if e.Time.After(t) {
			t = e.Time
		}
	}
	return t
}

// clear empties the record (via netd if it runs, else the file).
func (s blockedSource) clear(ctx context.Context) error {
	if s.ctl != "" {
		if err := netd.ClearBlocked(ctx, s.ctl); err == nil {
			return nil
		}
	}
	err := os.Remove(s.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// matches fuzzy-matches o's text against t's target, not its suggestion.
func (o blockedOpts) matches(t blocks.Target) bool {
	_, ok := ui.Fuzzy(o.text, t.Target)
	return ok
}

func (o blockedOpts) matchesEvent(e blocks.Event) bool {
	if o.view.Kind != "" && e.Kind != o.view.Kind {
		return false
	}
	var s blocks.State
	s.Add(e)
	return o.matches(s.Targets[0])
}

// targetName is the host name of a target ("deb.debian.org:80" →
// deb.debian.org); "" for an address, the host or an offer.
func targetName(t string) string {
	n, _, _ := strings.Cut(t, ":")
	if n == "host" || strings.HasPrefix(n, "*.") || strings.Trim(n, "0123456789.") == "" {
		return ""
	}
	return n
}

// withGroups sets each target's Group, GroupAllow and AllowedBy from p's
// rules.
func withGroups(p *project.Project, ts []blocks.Target) []blocks.Target {
	if len(ts) == 0 {
		return ts
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	return allowedNow(rs, groupsOfTargets(rs, ts), netd.HostNetworks())
}

// groupsOfTargets is withGroups for rules rs, without AllowedBy.
func groupsOfTargets(rs *egress.Rules, ts []blocks.Target) []blocks.Target {
	ts = slices.Clone(ts)
	for i := range ts {
		ts[i].Group, ts[i].GroupAllow = groupSuggestion(rs, targetName(ts[i].Target), ts[i].Allow)
	}
	return ts
}

// allowedNow sets AllowedBy where rs now allows a target's suggestion, as
// filter test decides it (lan: @lan).
func allowedNow(rs *egress.Rules, ts []blocks.Target, lan []netip.Prefix) []blocks.Target {
	ts = slices.Clone(ts)
	for i := range ts {
		q, ok := egress.SuggestionQuery(ts[i].Allow)
		if !ok {
			continue
		}
		if e := rs.Explain(q, lan); e.Allowed && e.Rule != nil {
			ts[i].AllowedBy, ts[i].AllowedText = e.Rule.Num, e.Rule.Text
		} else {
			ts[i].Hidden = hiddenTakes(rs, lan, q)
		}
	}
	return ts
}

// blockedHidden are the Hidden warnings of ts, deduplicated.
func blockedHidden(ts []blocks.Target) []string {
	var out []string
	for _, t := range ts {
		for _, h := range t.Hidden {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}

// blockedList lists st's targets: still refused first (with groups and
// wildcard offers), then those rs allows by now; keep (nil: all) filters.
func blockedList(rs *egress.Rules, st *blocks.State, v blocks.View, now time.Time, keep func(blocks.Target) bool) []blocks.Target {
	var open, allowed []blocks.Target
	for _, t := range allowedNow(rs, st.Targets, netd.HostNetworks()) {
		if t.AllowedNow() {
			allowed = append(allowed, t)
		} else {
			open = append(open, t)
		}
	}
	out := (&blocks.State{Targets: open}).List(v, now)
	v.Offers = false
	out = append(blocks.Together(groupsOfTargets(rs, out)), (&blocks.State{Targets: allowed}).List(v, now)...)
	if keep != nil {
		out = slices.DeleteFunc(out, func(t blocks.Target) bool { return !keep(t) })
	}
	return out
}

func filterBlocked(ctx context.Context, p *project.Project, w io.Writer, o blockedOpts) error {
	src, err := blockedSourceOf(ctx, p)
	if err != nil {
		return err
	}
	if o.clear {
		return clearBlocked(ctx, w, src)
	}
	if o.follow {
		return followBlocked(ctx, p, w, src, o)
	}
	st, _, err := src.state(ctx)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	fmt.Fprintln(w, reportHead(p, "blocked", tildeHome(src.file, home)))
	o.view.Offers = true
	_, b, _ := readRulesFile(p)
	rs, errs := parseRules(p, b)
	ts := blockedList(rs, st, o.view, time.Now(), o.matches)
	if len(ts) > 0 {
		writeBlockedTable(w, ts, time.Now())
	}
	w = ui.Problems(w)
	warnRuleErrors(ctx, p, w, errs, "vmchamp filter")
	for _, h := range blockedHidden(ts) {
		ui.Warn(w, "%s", h)
	}
	switch {
	case len(ts) > 0:
		ui.Problem(w, ui.KindHint, "add one with vmchamp filter add RULE", "vmchamp filter · easier: pick and allow there")
	case len(st.Targets) == 0:
		ui.Problem(w, ui.KindHint, "nothing blocked yet", "vmchamp filter blocked --follow · follows it live")
	case o.text != "":
		ui.Hint(w, "nothing blocked matches %q", o.text)
	default:
		ui.Hint(w, "nothing blocked matches --since or --kind")
	}
	modeHint(p, w)
	return nil
}

// writeBlockedTable writes ts as a table: target, the group its name
// is in (a column only if one is), count, last seen, kinds, the rule
// that would allow it.
func writeBlockedTable(w io.Writer, ts []blocks.Target, now time.Time) {
	grouped := slices.ContainsFunc(ts, func(t blocks.Target) bool { return t.Group != "" })
	var rows [][]string
	for _, t := range ts {
		row := []string{t.Target}
		if grouped {
			row = append(row, t.Group)
		}
		rows = append(rows, append(row, fmt.Sprint(t.Count), ui.AgoAt(t.Last, now), strings.Join(t.Kinds, ","), blockedSuggestion(t)))
	}
	if grouped {
		ui.Table(w, []string{"target", "group", "count", "last seen", "kind", "allow with"}, rows, 2)
		return
	}
	ui.Table(w, []string{"target", "count", "last seen", "kind", "allow with"}, rows, 1)
}

// blockedSuggestion is the one rule that allows t, with notes on it:
// its group's rule when it has a group (the group column names it),
// else its own; --json keeps both.
func blockedSuggestion(t blocks.Target) string {
	if t.AllowedBy != 0 {
		return fmt.Sprintf("already allowed (rule %d: %s)", t.AllowedBy, t.AllowedText)
	}
	if t.GroupAllow != "" {
		s := t.GroupAllow
		if t.Rule != 0 {
			s += fmt.Sprintf(" (denied by rule %d: %s)", t.Rule, t.RuleText)
		}
		return s
	}
	s := t.Allow
	switch {
	case s == "" && egress.HostName(targetName(t.Target)):
		s = "- (the host is @host, at its address: allow ip/tcp @host:<port>)"
	case s == "":
		s = "-"
	}
	if t.Names > 0 {
		s += fmt.Sprintf(" (%d names)", t.Names)
	}
	if t.Rule != 0 {
		s += fmt.Sprintf(" (denied by rule %d: %s)", t.Rule, t.RuleText)
	}
	return s
}

func eventLine(e blocks.Event, rs *egress.Rules) string {
	var s blocks.State
	s.Add(e)
	t := groupsOfTargets(rs, s.Targets)[0]
	why := "no rule allows it"
	if e.Rule != 0 {
		why = fmt.Sprintf("rule %d: %s", e.Rule, e.RuleText)
	}
	sug := ""
	if r := cmp.Or(t.GroupAllow, t.Allow); r != "" {
		sug = "  " + ui.Cyan(r)
	}
	tgt := t.Target
	if t.Group != "" {
		tgt += "  " + t.Group
	}
	return fmt.Sprintf("%s  %-4s  %s  %s%s", e.Time.Local().Format("15:04:05"), e.Kind, tgt, ui.Dim(why), sug)
}

// followBlocked is filter blocked --follow: prints new refusals until
// Ctrl+C or the network stops; earlier ones only as a count.
func followBlocked(ctx context.Context, p *project.Project, w io.Writer, src blockedSource, o blockedOpts) error {
	st, ch, err := src.follow(ctx)
	if err != nil {
		return err
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	n := 0
	for _, e := range st.Events {
		if (o.view.Since == 0 || time.Since(e.Time) <= o.view.Since) && o.matchesEvent(e) {
			n++
		}
	}
	if n > 0 {
		ui.Problem(w, ui.KindHint, fmt.Sprintf("%d blocked earlier", n), "vmchamp filter blocked · lists them")
	}
	fmt.Fprintln(w, ui.Dim("following what the rules refuse, until Ctrl+C"))
	modeHint(p, w)
	for m := range ch {
		switch {
		case m.Clear:
			ui.Hint(w, "the record was cleared")
		case o.matchesEvent(*m.Event):
			fmt.Fprintln(w, eventLine(*m.Event, rs))
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	ui.Hint(w, "the machine's network stopped")
	return nil
}

// clearBlocked is filter blocked --clear: no question, the user typed it
// and it is only a record of what was refused (user 2026-12-11).
func clearBlocked(ctx context.Context, w io.Writer, src blockedSource) error {
	st, _, err := src.state(ctx)
	if err != nil {
		return err
	}
	if len(st.Targets) == 0 {
		fmt.Fprintln(w, "nothing cleared"+ui.Aside("no blocks recorded"))
		return nil
	}
	if err := src.clear(ctx); err != nil {
		return err
	}
	fmt.Fprintf(w, "cleared %d blocked %s\n", len(st.Targets), plural(len(st.Targets), "target"))
	return nil
}

// unattendedBlocked prints the record as JSON.
func unattendedBlocked(ctx context.Context, args []string) error {
	fl := newFlags("unattended blocked")
	recent := fl.Bool("recent", false, "sort by last seen, not by count")
	since := fl.Duration("since", 0, "show only targets seen in the last `DURATION`")
	kind := fl.String("kind", "", "show only refusals of `KIND`: dns, tcp, udp or icmp")
	events := fl.Bool("events", false, "also list single refusals (the last 10000)")
	p, _, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	if *kind != "" && !slices.Contains(blocks.Kinds, *kind) {
		commandError(fl.Name(), "--kind %s: one of %s", *kind, strings.Join(blocks.Kinds, ", "))
	}
	return blockedJSON(ctx, os.Stdout, p, blocks.View{Recent: *recent, Since: *since, Kind: *kind}, *events)
}

// blockedJSON writes p's record as JSON; events adds single refusals.
func blockedJSON(ctx context.Context, w io.Writer, p *project.Project, v blocks.View, events bool) error {
	src, err := blockedSourceOf(ctx, p)
	if err != nil {
		return err
	}
	st, live, err := src.state(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	out := unattendedBlocks{Name: p.Name, Network: projectNetwork(p), Live: live, File: src.file,
		Targets: withGroups(p, st.List(v, now)), Offers: blocks.Offers(st.List(v, now)), Events: []blocks.Event{}}
	if out.Targets == nil {
		out.Targets = []blocks.Target{}
	}
	if out.Offers == nil {
		out.Offers = []blocks.Target{}
	}
	if events {
		for _, e := range st.Events {
			if (v.Since == 0 || now.Sub(e.Time) <= v.Since) && (v.Kind == "" || e.Kind == v.Kind) {
				out.Events = append(out.Events, e)
			}
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// unattendedBlocks is what vmchamp unattended blocked prints. Fields are
// only added, none renamed or removed.
type unattendedBlocks struct {
	Name    string `json:"name"`
	Network string `json:"network,omitempty"` // the project's network mode: only filtered records
	Live    bool   `json:"live"`              // from the running machine's netd, else from file
	File    string `json:"file"`              // the record saved on the host
	// Targets are refused targets with suggestions, sorted by count (or
	// last seen with --recent).
	Targets []blocks.Target `json:"targets"`
	// Offers are wildcard rules for refused domains (allow *.example.com).
	Offers []blocks.Target `json:"offers"`
	Events []blocks.Event  `json:"events"` // with --events, oldest first
}
