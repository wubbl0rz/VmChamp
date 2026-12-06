package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// takeWarning is the warning that vmchamp's @github would take
// github.com in rule n of hidingRules-like rules.
func takeWarning(n string) string {
	return "@github: vmchamp's @github would take github.com in rule " + n + ", but yours (the global groups) hides it; rename yours to use vmchamp's"
}

// filter test, on the host and through the bridge, warns when the
// user's group hides one of vmchamp's that would take the target in a
// rule naming it: denied, or decided by a later rule; not when
// vmchamp's would not take it either.
func TestFilterTestHiddenTakes(t *testing.T) {
	const later = "allow name/https @github:@https\ndeny name/https *:@https\n"
	for _, c := range []struct {
		what, groups, rules, target string
		want                        string // "": no such warning
	}{
		{"denied", hidingGroups, hidingRules, "github.com", takeWarning("1")},
		{"a later rule decides", hidingGroups, later, "github.com", takeWarning("1")},
		{"vmchamp's would not either", hidingGroups, hidingRules, "nothing.example", ""},
		{"nothing hidden", "", "allow name/https @github:@https\n", "github.com", ""},
	} {
		p := netProject(t, c.rules)
		writeGlobalGroups(t, c.groups)
		var out bytes.Buffer
		q := egress.Query{Proto: "tcp", Name: c.target, Port: 443, Carries: egress.WhatTLS}
		if _, err := filterTest(context.Background(), p, &out, c.target, q); err != nil {
			t.Fatal(err)
		}
		got, err := netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: c.target})
		if err != nil {
			t.Fatal(err)
		}
		var tv guest.NetTest
		if err := json.Unmarshal([]byte(got), &tv); err != nil {
			t.Fatal(err)
		}
		var rendered bytes.Buffer
		guest.WriteNetTest(&rendered, &tv)
		if c.want == "" {
			if strings.Contains(out.String(), "would take") || strings.Contains(got, "would take") {
				t.Errorf("%s: host\n%s\nbridge %s", c.what, out.String(), got)
			}
			continue
		}
		if !strings.Contains(out.String(), "warning: "+c.want) {
			t.Errorf("%s: host\n%s", c.what, out.String())
		}
		if !strings.Contains(strings.Join(tv.Warnings, "\n"), c.want) || !strings.Contains(rendered.String(), "warning: "+c.want+"\n") {
			t.Errorf("%s: bridge %s\nrendered\n%s", c.what, got, rendered.String())
		}
	}
}

// filter blocked, its view for the machine and unattended blocked say
// it per target still refused.
func TestBlockedHiddenTakes(t *testing.T) {
	now := time.Now()
	p := blockedProject(t, []blocks.Event{
		{Time: now.Add(-time.Minute), Kind: "dns", Name: "github.com"},
		{Time: now.Add(-time.Minute), Kind: "dns", Name: "pypi.org"},
	})
	path, _ := p.RulesFile()
	if err := os.WriteFile(path, []byte(hidingRules), 0o600); err != nil {
		t.Fatal(err)
	}
	writeGlobalGroups(t, hidingGroups)
	want := takeWarning("1")
	var out bytes.Buffer
	if err := filterBlocked(context.Background(), p, &out, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), want) != 1 {
		t.Errorf("filter blocked:\n%s", out.String())
	}
	got, err := netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetBlocked})
	if err != nil {
		t.Fatal(err)
	}
	var bv guest.NetBlocked
	json.Unmarshal([]byte(got), &bv)
	var rendered bytes.Buffer
	guest.WriteNetBlocked(&rendered, &bv, now)
	if !strings.Contains(rendered.String(), "warning: "+want+"\n") {
		t.Errorf("machine:\n%s", rendered.String())
	}
	out.Reset()
	if err := blockedJSON(context.Background(), &out, p, blocks.View{}, false); err != nil {
		t.Fatal(err)
	}
	var u unattendedBlocks
	if err := json.Unmarshal(out.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	for _, tg := range u.Targets {
		switch tg.Target {
		case "github.com":
			if len(tg.Hidden) != 1 || tg.Hidden[0] != want {
				t.Errorf("github.com: %q", tg.Hidden)
			}
		case "pypi.org":
			if tg.Hidden != nil {
				t.Errorf("pypi.org: %q", tg.Hidden)
			}
		}
	}
	if !strings.Contains(out.String(), `"hidden": [`) {
		t.Errorf("unattended blocked: %s", out.String())
	}
}
