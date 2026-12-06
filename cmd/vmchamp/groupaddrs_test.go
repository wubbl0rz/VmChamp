package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// addrsProject is an isolated project with a name group @x (an exact
// name, a wildcard with an exclude) used by a name/ rule and @y (a
// name) used by an ip/ rule,
// whose netd answers names (err: its error instead).
func addrsProject(t *testing.T, as []netd.NameAddr, err error) *project.Project {
	t.Helper()
	p := isolatedProject(t)
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	writeGlobalGroups(t, "group @x\n  include a.example\n  include *.cdn.example\n  include b.example\n  exclude bad.cdn.example\n\ngroup @y\n  include c.example\n")
	rules := "allow name/https @x:@https\nallow ip/tcp @y:22\nallow name/https other.example:@https\n"
	if werr := os.WriteFile(path, []byte(rules), 0o600); werr != nil {
		t.Fatal(werr)
	}
	old := netdNames
	netdNames = func(context.Context, *project.Project) ([]netd.NameAddr, int, error) { return as, 0, err }
	t.Cleanup(func() { netdNames = old })
	return p
}

// held is the address a handed out for name ago before now.
func held(name, a string, now time.Time, ago time.Duration) netd.NameAddr {
	at := now.Add(-ago)
	return netd.NameAddr{Name: name, Addr: netip.MustParseAddr(a), Answered: at, Until: at.Add(egress.HoldFor)}
}

func TestGroupsShowLive(t *testing.T) {
	now := time.Now()
	as := []netd.NameAddr{
		held("a.example", "93.184.0.1", now, 10*time.Second),
		held("a.example", "93.184.0.2", now, 10*time.Second),
		held("a.example", "93.184.0.3", now, 2*time.Minute),
		held("a.example", "93.184.0.4", now, 3*time.Minute),
		held("bad.cdn.example", "93.184.9.9", now, time.Second), // excluded
		held("other.example", "93.184.8.8", now, time.Second),   // not the group's
	}
	for i := range 7 {
		as = append(as, held(fmt.Sprintf("n%d.cdn.example", i), fmt.Sprintf("93.184.1.%d", i), now, time.Minute))
	}
	p := addrsProject(t, as, nil)
	var out strings.Builder
	if err := groupsShow(context.Background(), p, &out, "@x", false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"live, from the running netd of " + p.Name,
		"a.example         93.184.0.1, 93.184.0.2, 93.184.0.3 +1 more  just now",
		"*.cdn.example     7 names asked for",
		"  n0.cdn.example  93.184.1.0  1m ago",
		"  n4.cdn.example",
		"  …               +2 more names (--verbose)",
		"not asked for lately: b.example",
		"rule 1 (name/): by the name a flow carries",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("show lacks %q:\n%s", want, s)
		}
	}
	for _, not := range []string{"bad.cdn.example ", "other.example", "n5.cdn.example"} {
		if strings.Contains(s, not) {
			t.Errorf("show has %q:\n%s", not, s)
		}
	}
	out.Reset()
	if err := groupsShow(context.Background(), p, &out, "@y", false); err != nil || !strings.Contains(out.String(), "rule 2 (ip/): by these addresses") {
		t.Errorf("show @y: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := groupsShow(context.Background(), p, &out, "@x", true); err != nil {
		t.Fatal(err)
	}
	s = out.String()
	for _, want := range []string{"93.184.0.4", "n6.cdn.example", "answered 3m ago, open until "} {
		if !strings.Contains(s, want) {
			t.Errorf("show --verbose lacks %q:\n%s", want, s)
		}
	}

	out.Reset()
	if err := groupsJSON(context.Background(), &out, p, []string{"@x"}); err != nil {
		t.Fatal(err)
	}
	var all unattendedGroupsOut
	if err := json.Unmarshal([]byte(out.String()), &all); err != nil || len(all.Groups) != 1 {
		t.Fatal(err, out.String())
	}
	v := all.Groups[0]
	if v.Live == nil || !v.Live.Running || len(v.Live.Names) != 8 || v.Live.Names[0].Name != "a.example" || len(v.Live.Names[0].Addrs) != 4 ||
		v.Live.Names[1].Entry != "*.cdn.example" || len(v.UsedBy) != 1 || v.Live.HoldFor != 900 || len(v.Live.NotAsked) != 1 {
		t.Errorf("json: %s", out.String())
	}
}

// No machine: one line, the static content as before; netd in another
// mode: its error.
func TestGroupsShowNoMachine(t *testing.T) {
	p := addrsProject(t, nil, errNoNetd)
	var out strings.Builder
	if err := groupsShow(context.Background(), p, &out, "@x", false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "  include *.cdn.example\n") || !strings.Contains(s, "no machine of "+p.Name+" runs: no live addresses") || strings.Contains(s, "live, from") {
		t.Errorf("show:\n%s", s)
	}
	out.Reset()
	if err := groupsJSON(context.Background(), &out, p, []string{"@x"}); err != nil || !strings.Contains(out.String(), "\"running\": false,\n        \"hold_for_seconds\": 900,\n        \"names\": [],\n        \"not_asked\": []") {
		t.Errorf("json: %v\n%s", err, out.String())
	}
	p = addrsProject(t, nil, errors.New("not in network mode filtered (in internet)"))
	out.Reset()
	groupsShow(context.Background(), p, &out, "@x", false)
	if !strings.Contains(out.String(), "does not tell: not in network mode filtered (in internet)") {
		t.Errorf("show in internet:\n%s", out.String())
	}
	// An address group: nothing live.
	out.Reset()
	groupsShow(context.Background(), p, &out, "@lan", false)
	if strings.Contains(out.String(), "live") {
		t.Errorf("show @lan:\n%s", out.String())
	}
}
