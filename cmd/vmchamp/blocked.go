package main

// What network mode filtered refused (package blocks), with the rule that
// would allow each, for the filter view and unattended blocked. Read live
// from netd's control socket, else from the file netd saves (polled when
// the view follows it).

import (
	"context"
	"encoding/json"
	"errors"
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
)

// blockedSource is the running netd's control socket (ctl, "" if none),
// else the saved file.
type blockedSource struct {
	ctl, file string
}

// blockedPoll is how often following without netd looks at the file.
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

// unattendedBlocked prints the record as JSON.
func unattendedBlocked(ctx context.Context, args []string) error {
	fl := newFlags("unattended blocked")
	recent := fl.Bool("recent", false, "sort by last seen, not by count")
	since := &durationText{}
	fl.Var(since, "since", "show only targets seen in the last `DURATION`")
	kind := fl.String("kind", "", "show only refusals of `KIND`: dns, tcp, udp or icmp")
	events := fl.Bool("events", false, "also list single refusals (the last 10000)")
	p, _, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	switch {
	case *kind != "" && !slices.Contains(blocks.Kinds, *kind):
		commandError(fl.Name(), "--kind %s: one of %s", *kind, strings.Join(blocks.Kinds, ", "))
	case since.d < 0:
		commandError(fl.Name(), "--since %s: must be positive, as 1h", since.text)
	}
	return blockedJSON(ctx, os.Stdout, p, blocks.View{Recent: *recent, Since: since.d, Kind: *kind}, *events)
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
