package blocks

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What netd records reads back the same: names, ports, addresses, the host.
func TestUntrustedKeepsRecords(t *testing.T) {
	var s State
	for _, e := range []Event{
		{Kind: "dns", Name: "a.example.com"},
		{Kind: "tcp", Name: "b.example.com", Addr: "1.2.3.4", Port: 443},
		{Kind: "tcp", Name: "c.example.com", Addr: "1.2.3.4", Port: 80},
		{Kind: "tcp", Name: "d.example.com", Addr: "1.2.3.4", Port: 8443, Carries: "https"},
		{Kind: "tcp", Name: "e.example.com", Addr: "1.2.3.4", Port: 8080, Carries: "http"},
		{Kind: "tcp", Name: "f.example.com", Addr: "1.2.3.4", Port: 22},
		{Kind: "tcp", Addr: "1.2.3.4", Port: 22},
		{Kind: "udp", Addr: "1.2.3.4", Port: 53},
		{Kind: "tcp", Addr: "host", Port: 5432},
		{Kind: "icmp", Addr: "1.2.3.4"},
		{Kind: "icmp", Name: "g.example.com", Addr: "1.2.3.4"},
		{Kind: "dns", Name: "host.docker.internal"},
	} {
		e.Time = time.Unix(1, 0).UTC()
		s.Add(e)
	}
	path := filepath.Join(t.TempDir(), "r")
	if err := Save(path, &s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || len(got.Targets) != len(s.Targets) {
		t.Fatalf("%v, %d of %d targets", err, len(got.Targets), len(s.Targets))
	}
	for i, w := range s.Targets {
		if g := got.Targets[i]; g.Target != w.Target || g.Allow != w.Allow {
			t.Errorf("%q %q, want %q %q", g.Target, g.Allow, w.Target, w.Allow)
		}
	}
}

// A netd that a machine took over neither writes to the terminal nor has a
// wide rule taken for a harmless target.
func TestUntrustedRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r")
	os.WriteFile(path, []byte(`{"targets":[
{"target":"\u001b]52;c;ZXZpbA==\u0007github.com:443","kinds":["dns","\u001b[2J"],"count":1,"suggest":"allow ip/tcp 0.0.0.0/0:@allports","rule_text":"\u001b[2Jx","group":"@github","group_suggest":"allow ip/tcp 0.0.0.0/0:@allports"}],
"events":[{"kind":"dns","name":"\u001b]52;c;ZXZpbA==\u0007x","rule_text":"\u202ex"}]}`), 0o600)
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	g := s.Targets[0]
	if g.Target != "github.com:443" || g.Allow != "" || g.GroupAllow != "" || g.Group != "" || len(g.Kinds) != 1 || g.RuleText != "x" {
		t.Errorf("%+v", g)
	}
	if e := s.Events[0]; e.Name != "x" || e.RuleText != "x" {
		t.Errorf("%+v", e)
	}
}
