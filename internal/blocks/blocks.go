// Package blocks is the record of what a machine in network mode
// filtered was refused: the last MaxEvents refusals (Event) and a
// summary per target (Target) with the rule line that would allow it.
// netd keeps it (Recorder) and saves it beside the project's rules file
// (Path); vmchamp filter blocked shows it, vmchamp filter add offers its
// suggestions. It is a record of what the machine tried to reach: on
// the host only, capped, cleared by filter blocked --clear and removed
// by rm.
package blocks

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// The sizes of the record: the events kept (some 100 bytes each), the
// targets summed up (the least recently seen goes first), and the
// events a save keeps of them.
var (
	MaxEvents  = 10000
	MaxTargets = 2000
	SaveEvents = 2000
)

// Kinds are the kinds of a refusal: a name netd's DNS refused, or a
// flow of a protocol.
var Kinds = []string{"dns", "tcp", "udp", "icmp"}

// Event is one refusal.
type Event struct {
	Time time.Time `json:"time"`
	Kind string    `json:"kind"`           // dns, tcp, udp or icmp
	Name string    `json:"name,omitempty"` // the name asked (dns), carried (TLS, HTTP) or the address was given out for
	Addr string    `json:"addr,omitempty"` // the IPv4 address, or host (the host alias)
	Port int       `json:"port,omitempty"` // tcp and udp
	// Carries is what a tcp flow carried Name as: "https" (its TLS
	// server name) or "http" (its HTTP Host); "": not known, or Name is
	// the name its address was given out for.
	Carries string `json:"carries,omitempty"`
	// Rule is the deny rule that refused it; 0: no rule allowed it.
	Rule     int    `json:"rule,omitempty"`
	RuleText string `json:"rule_text,omitempty"`
}

// Suggest is the rule line that would allow e, "" if none would (a
// name no rule can take, the host by a name): egress.SuggestCarried, as
// allow name/https NAME:@https for a name netd's DNS refused or HTTPS
// (NAME:PORT for a TLS server name on another port), allow ip/tcp
// NAME:PORT for a name off 80 and 443 that carried none, allow ip/tcp
// A/32:PORT for an address, allow ip/tcp @host:PORT for the host.
func (e Event) Suggest() string {
	carried := map[string]string{"https": egress.WhatTLS, "http": egress.WhatHTTP}[e.Carries]
	return egress.SuggestCarried(e.Kind, e.Name, e.Addr, e.Port, carried)
}

// host is what e went to: its name, else its address.
func (e Event) host() string {
	h := cmp.Or(e.Name, e.Addr)
	if e.Port != 0 {
		h = fmt.Sprintf("%s:%d", h, e.Port)
	}
	return h
}

// key is what e is summed up by: its suggestion, so that a name refused
// by DNS and its HTTPS flow are one target.
func (e Event) key() string { return cmp.Or(e.Suggest(), e.target()) }

// target is how a target of e shows: a name (its HTTPS or DNS, which
// one suggestion takes), else where it went: name:port, address:port,
// host:port, or a name or address (icmp).
func (e Event) target() string {
	if n, ok := strings.CutPrefix(e.Suggest(), offerPrefix); ok && strings.HasSuffix(n, offerSuffix) {
		return strings.TrimSuffix(n, offerSuffix)
	}
	return e.host()
}

// Target is the summary of the refusals of one target.
type Target struct {
	Target string    `json:"target"`            // a name, name:port, address:port, host:port, or *.domain (an offer)
	Kinds  []string  `json:"kinds"`             // of its refusals, in Kinds' order
	Count  int       `json:"count"`             // its refusals
	First  time.Time `json:"first"`             // the first seen
	Last   time.Time `json:"last"`              // the last seen
	Allow  string    `json:"suggest,omitempty"` // the rule line that would allow it; "": none would
	// Rule is the deny rule that refused it last (RuleText its text);
	// 0: no rule allowed it. An allow below that rule never matches:
	// add it above.
	Rule     int    `json:"rule,omitempty"`
	RuleText string `json:"rule_text,omitempty"`
	// Names: an offer of a wildcard (allow *.domain), made of this many
	// targets' names under domain; 0: one target.
	Names int `json:"names,omitempty"`
	// Group is a group of the project's rules the target's name is in
	// ("@debian"), GroupAllow the rule line that would allow the group
	// as Allow would the target; set by vmchamp, which knows the
	// groups, not by netd's record.
	Group      string `json:"group,omitempty"`
	GroupAllow string `json:"group_suggest,omitempty"`
	// AllowedBy is the rule of the project's rules that allows what was
	// refused by now (its suggestion's flow, as vmchamp filter test
	// decides it), AllowedText its text; 0: none does. Set by vmchamp.
	AllowedBy   int    `json:"allowed_by,omitempty"`
	AllowedText string `json:"allowed_text,omitempty"`
	// AllowedTimed: a timed rule (vmchamp filter add --for) allows it by
	// now, its name ("t1", AllowedBy 0) and its end AllowedUntil.
	AllowedTimed string    `json:"allowed_timed,omitempty"`
	AllowedUntil time.Time `json:"allowed_until,omitzero"`
	// Hidden are warnings that a group of vmchamp's, hidden by one of
	// the user's of its name, would take the target in a rule naming
	// it (vmchamp filter test says them too). Set by vmchamp.
	Hidden []string `json:"hidden,omitempty"`
}

// Together is ts in their order, but the targets of one group (Group)
// together: each right after the first of its group.
func Together(ts []Target) []Target {
	out := make([]Target, 0, len(ts))
	done := make([]bool, len(ts))
	for i, t := range ts {
		if done[i] {
			continue
		}
		out = append(out, t)
		if t.Group == "" {
			continue
		}
		for j := i + 1; j < len(ts); j++ {
			if !done[j] && ts[j].Group == t.Group {
				out = append(out, ts[j])
				done[j] = true
			}
		}
	}
	return out
}

// AllowedNow tells whether a rule allows t by now (AllowedBy,
// AllowedTimed).
func (t *Target) AllowedNow() bool { return t.AllowedBy != 0 || t.AllowedTimed != "" }

// HasKind tells whether t was refused as kind.
func (t *Target) HasKind(kind string) bool { return slices.Contains(t.Kinds, kind) }

// State is the record: the targets, unsorted, and the events, oldest
// first.
type State struct {
	Targets []Target `json:"targets"`
	Events  []Event  `json:"events"`
	index   map[string]int
}

// Add records e.
func (s *State) Add(e Event) {
	if s.index == nil || len(s.index) != len(s.Targets) {
		s.reindex()
	}
	s.Events = append(s.Events, e)
	if len(s.Events) > MaxEvents+MaxEvents/4 {
		s.Events = slices.Clone(s.Events[len(s.Events)-MaxEvents:])
	}
	k := e.key()
	i, ok := s.index[k]
	if !ok {
		if len(s.Targets) >= MaxTargets {
			s.dropOldest()
		}
		s.Targets = append(s.Targets, Target{Target: e.target(), Allow: e.Suggest(), First: e.Time})
		i = len(s.Targets) - 1
		s.index[k] = i
	}
	t := &s.Targets[i]
	t.Count++
	if e.Time.After(t.Last) {
		t.Last = e.Time
	}
	if e.Time.Before(t.First) {
		t.First = e.Time
	}
	t.Rule, t.RuleText = e.Rule, e.RuleText
	if !t.HasKind(e.Kind) {
		t.Kinds = append(t.Kinds, e.Kind)
		slices.SortFunc(t.Kinds, func(a, b string) int { return slices.Index(Kinds, a) - slices.Index(Kinds, b) })
	}
}

func (s *State) reindex() {
	s.index = make(map[string]int, len(s.Targets))
	for i, t := range s.Targets {
		s.index[t.key()] = i
	}
}

// dropOldest drops the target seen the longest ago.
func (s *State) dropOldest() {
	old := 0
	for i, t := range s.Targets {
		if t.Last.Before(s.Targets[old].Last) {
			old = i
		}
	}
	s.Targets = slices.Delete(s.Targets, old, old+1)
	s.reindex()
}

// Clone is a copy of s that shares nothing.
func (s *State) Clone() State {
	c := State{Targets: slices.Clone(s.Targets), Events: slices.Clone(s.Events)}
	for i := range c.Targets {
		c.Targets[i].Kinds = slices.Clone(c.Targets[i].Kinds)
	}
	return c
}

// key of a target as Add keys it, for the targets s already has.
func (t *Target) key() string { return cmp.Or(t.Allow, t.Target) }

// The suggestions of a name Offers sums up: allow name/https NAME:@https.
const (
	offerPrefix = "allow name/https "
	offerSuffix = ":@https"
)

// Offers are the wildcards for ts: where two or more of the names that
// a plain allow NAME would allow share a domain of two labels or more,
// allow *.domain, the most specific domain for the same names only.
func Offers(ts []Target) []Target {
	names := map[string]*Target{}
	for i := range ts {
		t := &ts[i]
		if n, ok := strings.CutPrefix(t.Allow, offerPrefix); ok && strings.HasSuffix(n, offerSuffix) {
			if n = strings.TrimSuffix(n, offerSuffix); !strings.ContainsAny(n, " :*@") {
				names[n] = t
			}
		}
	}
	under := map[string][]string{} // domain: the names under it
	for n := range names {
		labels := strings.Split(n, ".")
		for i := 1; i < len(labels)-1; i++ {
			d := strings.Join(labels[i:], ".")
			under[d] = append(under[d], n)
		}
	}
	var out []Target
	for d, ns := range under {
		if len(ns) < 2 {
			continue
		}
		// A longer domain with the same names is the better offer.
		better := false
		for d2, ns2 := range under {
			if len(ns2) == len(ns) && len(d2) > len(d) && strings.HasSuffix(d2, "."+d) {
				better = true
				break
			}
		}
		if better {
			continue
		}
		o := Target{Target: "*." + d, Allow: offerPrefix + "*." + d + offerSuffix, Names: len(ns)}
		for _, n := range ns {
			t := names[n]
			o.Count += t.Count
			if o.First.IsZero() || t.First.Before(o.First) {
				o.First = t.First
			}
			if t.Last.After(o.Last) {
				o.Last = t.Last
			}
			if t.Rule != 0 && o.Rule == 0 {
				o.Rule, o.RuleText = t.Rule, t.RuleText
			}
			for _, k := range t.Kinds {
				if !slices.Contains(o.Kinds, k) {
					o.Kinds = append(o.Kinds, k)
				}
			}
		}
		slices.SortFunc(o.Kinds, func(a, b string) int { return slices.Index(Kinds, a) - slices.Index(Kinds, b) })
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Target) int { return strings.Compare(a.Target, b.Target) })
	return out
}

// View is how a list of targets is picked and sorted.
type View struct {
	Recent bool          // by last seen, else by count
	Since  time.Duration // only those seen within it; 0: all
	Kind   string        // only those refused as kind; "": all
	Offers bool          // with the wildcard offers (Offers)
}

// List is s's targets as v says, at now; sorted by count (then last
// seen), or with v.Recent by last seen (then count).
func (s *State) List(v View, now time.Time) []Target {
	ts := slices.Clone(s.Targets)
	if v.Offers {
		ts = append(ts, Offers(s.Targets)...)
	}
	ts = slices.DeleteFunc(ts, func(t Target) bool {
		return v.Since > 0 && now.Sub(t.Last) > v.Since || v.Kind != "" && !t.HasKind(v.Kind)
	})
	slices.SortStableFunc(ts, func(a, b Target) int {
		byCount, byLast := cmp.Compare(b.Count, a.Count), b.Last.Compare(a.Last)
		if v.Recent {
			return cmp.Or(byLast, byCount, strings.Compare(a.Target, b.Target))
		}
		return cmp.Or(byCount, byLast, strings.Compare(a.Target, b.Target))
	})
	return ts
}
