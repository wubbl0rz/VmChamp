package blocks

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// FuzzSuggest: what a machine was refused (its names come from the
// machine: DNS questions, TLS server names, HTTP Hosts) gets no
// suggestion or one the rules read as the same line (the filter view
// and vmchamp-info filter blocked offer it to paste).
func FuzzSuggest(f *testing.F) {
	for _, e := range []Event{
		{Kind: "dns", Name: "github.com"},
		{Kind: "tcp", Name: "github.com", Addr: "140.82.121.4", Port: 443, Carries: "https"},
		{Kind: "tcp", Name: "a.b", Addr: "1.2.3.4", Port: 8080, Carries: "http"},
		{Kind: "tcp", Addr: "host", Port: 5432},
		{Kind: "udp", Name: "vpn.example.com", Addr: "1.2.3.4", Port: 51820},
		{Kind: "icmp", Addr: "1.1.1.1"},
		{Kind: "dns", Name: "x\" ; echo $(id) #.com"},
		{Kind: "dns", Name: "*.example.com"},
		{Kind: "tcp", Name: "@https", Addr: "1.2.3.4", Port: 443, Carries: "https"},
	} {
		f.Add(e.Kind, e.Name, e.Addr, e.Port, e.Carries)
	}
	f.Fuzz(func(t *testing.T, kind, name, addr string, port int, carries string) {
		e := Event{Kind: kind, Name: name, Addr: addr, Port: port, Carries: carries}
		s := e.Suggest()
		if s == "" {
			return
		}
		r, err := egress.ParseRule(s, shipped)
		if err != nil {
			t.Fatalf("%+v: suggests %q, which does not read: %v", e, s, err)
		}
		if r.Text != s || !r.Allow {
			t.Fatalf("%+v: suggests %q, which reads as %q", e, s, r.Text)
		}
	})
}

// FuzzLoad: a saved record reads or fails, never panics; Add of an event
// to one that reads, its lists, offers and a Save and Load again work,
// and the event's target has it counted. Every offer reads as a rule.
func FuzzLoad(f *testing.F) {
	for _, s := range []string{
		`{"targets":[],"events":[]}`,
		`{"targets":[{"target":"a.example.com","kinds":["dns"],"count":2,"first":"2026-12-03T12:00:00Z","last":"2026-12-03T12:05:00Z","suggest":"allow name/https a.example.com:@https"},{"target":"b.example.com","kinds":["tcp"],"count":1,"suggest":"allow name/https b.example.com:@https"}],"events":[{"time":"2026-12-03T12:00:00Z","kind":"dns","name":"a.example.com"}]}`,
		`{"targets":[{"target":"x","suggest":"k"},{"target":"y","suggest":"k"}]}`,
		`{"targets":[{"kinds":["nope"],"count":-5}]}`,
		`null`,
	} {
		f.Add([]byte(s), "dns", "b.example.com", "", 0)
		f.Add([]byte(s), "tcp", "", "host", 5432)
	}
	f.Fuzz(func(t *testing.T, b []byte, kind, name, addr string, port int) {
		path := filepath.Join(t.TempDir(), "p.blocked")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Load(path)
		if err != nil {
			return
		}
		e := Event{Time: t0, Kind: kind, Name: name, Addr: addr, Port: port}
		s.Add(e)
		found := false
		for _, tg := range s.Targets {
			if tg.key() == e.key() && tg.Count > 0 && tg.HasKind(kind) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%q: %+v not counted: %+v", b, e, s.Targets)
		}
		for _, v := range []View{{}, {Recent: true, Offers: true}, {Since: time.Hour, Kind: kind, Offers: true}} {
			Together(s.List(v, t0.Add(time.Minute)))
		}
		for _, o := range Offers(s.Targets) {
			if _, err := egress.ParseRule(o.Allow, shipped); err != nil {
				t.Fatalf("%q: offer %q does not read: %v", b, o.Allow, err)
			}
		}
		c := s.Clone()
		if err := Save(path, &c); err != nil {
			t.Fatalf("%q: Save: %v", b, err)
		}
		s2, err := Load(path)
		if err != nil {
			t.Fatalf("%q: saved, it does not read: %v", b, err)
		}
		if len(s2.Targets) != len(s.Targets) {
			t.Fatalf("%q: %d targets, saved and read %d", b, len(s.Targets), len(s2.Targets))
		}
	})
}
