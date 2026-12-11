package blocks

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

// shipped are vmchamp's groups, which suggestions use.
var shipped = []egress.GroupSource{egress.Shipped(nil, "")}

// Each refusal gets the line that would allow it, one the rules read.
func TestSuggest(t *testing.T) {
	cases := []struct {
		e    Event
		want string
	}{
		{Event{Kind: "dns", Name: "github.com"}, "allow name/https github.com:@https"},
		{Event{Kind: "tcp", Name: "github.com", Addr: "140.82.121.4", Port: 443}, "allow name/https github.com:@https"},
		{Event{Kind: "tcp", Name: "github.com", Addr: "140.82.121.4", Port: 80}, "allow name/http github.com:@http"},
		{Event{Kind: "tcp", Name: "github.com", Addr: "140.82.121.4", Port: 22}, "allow ip/tcp github.com:@ssh"},
		{Event{Kind: "tcp", Addr: "1.2.3.4", Port: 5432}, "allow ip/tcp 1.2.3.4/32:5432"},
		{Event{Kind: "tcp", Addr: "host", Port: 5432}, "allow ip/tcp @host:5432"},
		{Event{Kind: "udp", Addr: "8.8.8.8", Port: 53}, "allow ip/udp 8.8.8.8/32:@dns"},
		{Event{Kind: "udp", Name: "vpn.example.com", Addr: "1.2.3.4", Port: 51820}, "allow ip/udp vpn.example.com:51820"},
		{Event{Kind: "icmp", Addr: "1.1.1.1"}, "allow ip/icmp 1.1.1.1/32"},
		{Event{Kind: "icmp", Name: "example.com", Addr: "1.1.1.1"}, "allow ip/icmp example.com"},
		{Event{Kind: "dns", Name: "localhost"}, ""}, // a single label: no rule takes it
	}
	for _, c := range cases {
		got := c.e.Suggest()
		if got != c.want {
			t.Errorf("%+v: %q, want %q", c.e, got, c.want)
		}
		if got != "" {
			if _, err := egress.ParseRule(got, shipped); err != nil {
				t.Errorf("%q: %v", got, err)
			}
		}
	}
}

// A name refused by DNS and its HTTPS flow are one target; counts,
// first and last seen, kinds, the deny rule.
func TestStateAdd(t *testing.T) {
	var s State
	s.Add(Event{Time: t0, Kind: "dns", Name: "github.com"})
	s.Add(Event{Time: t0.Add(time.Minute), Kind: "tcp", Name: "github.com", Addr: "1.2.3.4", Port: 443})
	s.Add(Event{Time: t0.Add(2 * time.Minute), Kind: "tcp", Addr: "1.2.3.4", Port: 22, Rule: 3, RuleText: "deny ip/tcp 1.2.3.4/32:@ssh"})
	if len(s.Targets) != 2 {
		t.Fatalf("targets %+v", s.Targets)
	}
	gh := s.Targets[0]
	if gh.Target != "github.com" || gh.Count != 2 || !gh.First.Equal(t0) || !gh.Last.Equal(t0.Add(time.Minute)) || !slices.Equal(gh.Kinds, []string{"dns", "tcp"}) || gh.Allow != "allow name/https github.com:@https" || gh.Rule != 0 {
		t.Errorf("github.com %+v", gh)
	}
	ip := s.Targets[1]
	if ip.Target != "1.2.3.4:22" || ip.Allow != "allow ip/tcp 1.2.3.4/32:@ssh" || ip.Rule != 3 || ip.RuleText != "deny ip/tcp 1.2.3.4/32:@ssh" {
		t.Errorf("address %+v", ip)
	}
	if len(s.Events) != 3 {
		t.Errorf("events %d", len(s.Events))
	}
}

// The record is capped: events and targets (the least recently seen
// goes).
func TestStateCaps(t *testing.T) {
	defer func(e, ts int) { MaxEvents, MaxTargets = e, ts }(MaxEvents, MaxTargets)
	MaxEvents, MaxTargets = 8, 3
	var s State
	for i := range 30 {
		s.Add(Event{Time: t0.Add(time.Duration(i) * time.Second), Kind: "dns", Name: []string{"a.com", "b.com", "c.com", "d.com"}[i%4]})
	}
	if len(s.Events) > MaxEvents+MaxEvents/4 || len(s.Events) < MaxEvents {
		t.Errorf("%d events", len(s.Events))
	}
	if last := s.Events[len(s.Events)-1]; !last.Time.Equal(t0.Add(29 * time.Second)) {
		t.Errorf("last event %+v", last)
	}
	if len(s.Targets) != 3 {
		t.Errorf("targets %+v", s.Targets)
	}
	// 29 was b.com (29%4=1): kept with c.com and the one before it.
	names := []string{}
	for _, tg := range s.Targets {
		names = append(names, tg.Target)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a.com", "b.com", "d.com"}) {
		t.Errorf("kept %q", names)
	}
}

// Names of one domain get a wildcard offer, the most specific domain.
func TestOffers(t *testing.T) {
	var s State
	for i, n := range []string{"a.cdn.example.com", "b.cdn.example.com", "example.com", "x.other.org"} {
		s.Add(Event{Time: t0.Add(time.Duration(i) * time.Second), Kind: "dns", Name: n})
	}
	s.Add(Event{Time: t0, Kind: "tcp", Name: "c.cdn.example.com", Port: 22}) // a port: not a plain name
	os := Offers(s.Targets)
	if len(os) != 1 || os[0].Allow != "allow name/https *.cdn.example.com:@https" || os[0].Names != 2 || os[0].Count != 2 || os[0].Target != "*.cdn.example.com" {
		t.Errorf("offers %+v", os)
	}
	if _, err := egress.ParseRule(os[0].Allow, shipped); err != nil {
		t.Error(err)
	}
	// A third name only under example.com: that one too.
	s.Add(Event{Time: t0, Kind: "dns", Name: "www.example.com"})
	os = Offers(s.Targets)
	got := []string{}
	for _, o := range os {
		got = append(got, o.Allow)
	}
	if !slices.Equal(got, []string{"allow name/https *.cdn.example.com:@https", "allow name/https *.example.com:@https"}) {
		t.Errorf("offers %q", got)
	}
}

// List sorts by count or last seen and filters by time and kind.
func TestList(t *testing.T) {
	var s State
	for range 3 {
		s.Add(Event{Time: t0, Kind: "dns", Name: "many.com"})
	}
	s.Add(Event{Time: t0.Add(time.Hour), Kind: "tcp", Addr: "1.2.3.4", Port: 22})
	now := t0.Add(90 * time.Minute)
	names := func(ts []Target) (n []string) {
		for _, t := range ts {
			n = append(n, t.Target)
		}
		return n
	}
	if got := names(s.List(View{}, now)); !slices.Equal(got, []string{"many.com", "1.2.3.4:22"}) {
		t.Errorf("by count %q", got)
	}
	if got := names(s.List(View{Recent: true}, now)); !slices.Equal(got, []string{"1.2.3.4:22", "many.com"}) {
		t.Errorf("recent %q", got)
	}
	if got := names(s.List(View{Since: time.Hour}, now)); !slices.Equal(got, []string{"1.2.3.4:22"}) {
		t.Errorf("since %q", got)
	}
	if got := names(s.List(View{Kind: "dns"}, now)); !slices.Equal(got, []string{"many.com"}) {
		t.Errorf("kind %q", got)
	}
}

// The recorder takes repeats within Repeat as one, saves after a
// while and at Close, loads what was saved, tells subscribers, and
// Clear removes the file.
func TestRecorder(t *testing.T) {
	defer func(a, b time.Duration) { Repeat, SaveAfter = a, b }(Repeat, SaveAfter)
	Repeat, SaveAfter = time.Second, 20*time.Millisecond
	dir := t.TempDir()
	rules := filepath.Join(dir, "p-1.rules")
	path := Path(rules)
	if path != filepath.Join(dir, "p-1.blocked") {
		t.Fatalf("path %s", path)
	}
	r := Open(path, nil)
	st, ch, cancel := r.Subscribe()
	if len(st.Targets) != 0 {
		t.Fatal("not empty")
	}
	r.Record(Event{Time: t0, Kind: "dns", Name: "a.com"})
	r.Record(Event{Time: t0.Add(10 * time.Millisecond), Kind: "dns", Name: "a.com"}) // AAAA: the same
	r.Record(Event{Time: t0.Add(2 * time.Second), Kind: "dns", Name: "a.com"})
	r.Record(Event{Time: t0.Add(2 * time.Second), Kind: "tcp", Addr: "1.2.3.4", Port: 22})
	if s := r.State(); len(s.Events) != 3 || len(s.Targets) != 2 || s.Targets[0].Count != 2 {
		t.Errorf("state %+v", s)
	}
	for range 3 {
		select {
		case m := <-ch:
			if m.Event == nil {
				t.Errorf("message %+v", m)
			}
		case <-time.After(time.Second):
			t.Fatal("no message")
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not saved")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.Record(Event{Time: t0.Add(5 * time.Second), Kind: "icmp", Addr: "9.9.9.9"})
	r.Close() // saves at once
	if m := <-ch; m.Event == nil || m.Event.Kind != "icmp" {
		t.Errorf("icmp message %+v", m)
	}
	if _, ok := <-ch; ok {
		t.Error("subscription still open after Close")
	}
	cancel()
	s, err := Load(path)
	if err != nil || len(s.Targets) != 3 || len(s.Events) != 4 {
		t.Fatalf("loaded %+v, %v", s, err)
	}

	r = Open(path, nil) // netd again: it goes on with the record
	r.Record(Event{Time: t0.Add(10 * time.Second), Kind: "dns", Name: "a.com"})
	if s := r.State(); s.Targets[0].Count != 3 {
		t.Errorf("after reopen %+v", s.Targets[0])
	}
	_, ch, cancel = r.Subscribe()
	defer cancel()
	if err := r.Clear(); err != nil {
		t.Fatal(err)
	}
	if m := <-ch; !m.Clear {
		t.Errorf("clear message %+v", m)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file after Clear: %v", err)
	}
	if s := r.State(); len(s.Targets) != 0 || len(s.Events) != 0 {
		t.Errorf("after Clear %+v", s)
	}
	r.Close()
}

// Save keeps the last SaveEvents events.
func TestSaveCap(t *testing.T) {
	defer func(n int) { SaveEvents = n }(SaveEvents)
	SaveEvents = 5
	var s State
	for i := range 20 {
		s.Add(Event{Time: t0.Add(time.Duration(i) * time.Second), Kind: "dns", Name: "a.com"})
	}
	path := filepath.Join(t.TempDir(), "x.blocked")
	if err := Save(path, &s); err != nil {
		t.Fatal(err)
	}
	l, err := Load(path)
	if err != nil || len(l.Events) != 5 || !l.Events[4].Time.Equal(t0.Add(19*time.Second)) || l.Targets[0].Count != 20 {
		t.Errorf("loaded %+v %v", l, err)
	}
	if len(s.Events) != 20 {
		t.Error("Save changed the state")
	}
}

// Ignore leaves vmchamp's own tries out, for a while, tcp only.
func TestIgnore(t *testing.T) {
	r := Open("", nil)
	r.Ignore([]string{"10.0.2.1:22", "10.0.2.1:53"}, time.Minute)
	now := time.Now()
	r.Record(Event{Time: now, Kind: "tcp", Addr: "10.0.2.1", Port: 22})
	r.Record(Event{Time: now, Kind: "tcp", Addr: "10.0.2.1", Port: 80})
	r.Record(Event{Time: now.Add(2 * time.Minute), Kind: "tcp", Addr: "10.0.2.1", Port: 53})
	s := r.State()
	if len(s.Targets) != 2 || s.Targets[0].Target != "10.0.2.1:80" || s.Targets[1].Target != "10.0.2.1:53" {
		t.Errorf("%+v", s.Targets)
	}
}

// The targets of a group come together, after the first of them; the
// rest keep their order.
func TestTogether(t *testing.T) {
	ts := []Target{{Target: "a", Group: "@g"}, {Target: "b"}, {Target: "c", Group: "@h"}, {Target: "d", Group: "@g"}, {Target: "e", Group: "@h"}, {Target: "f"}}
	var got []string
	for _, x := range Together(ts) {
		got = append(got, x.Target)
	}
	if want := []string{"a", "d", "b", "c", "e", "f"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
