package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// A global group @github hides vmchamp's (hidingGroups); a rule with a
// comment uses it.
const (
	hidingGroups = "group @github\n  include git.example\n"
	hidingRules  = `allow name/https @github:@https  # for the mirror
allow name/https example.com:@https
`
)

// unattended groups lists every group, vmchamp's hidden one marked;
// with @group only those, a name group with its live part.
func TestUnattendedGroups(t *testing.T) {
	p := netProject(t, hidingRules)
	writeGlobalGroups(t, hidingGroups)
	var out bytes.Buffer
	if err := groupsJSON(context.Background(), &out, p, nil); err != nil {
		t.Fatal(err)
	}
	var v unattendedGroupsOut
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err, out.String())
	}
	var mine, hidden, https *groupJSON
	for i, g := range v.Groups {
		switch {
		case g.Name == "@github" && g.Hidden:
			hidden = &v.Groups[i]
		case g.Name == "@github":
			mine = &v.Groups[i]
		case g.Name == "@https":
			https = &v.Groups[i]
		}
		if g.Live != nil {
			t.Errorf("%s has live without @group", g.Name)
		}
	}
	if mine == nil || mine.Source != "global" || mine.Kind != "names" || !strings.Contains(mine.Hides, "hides vmchamp's @github") ||
		len(mine.UsedBy) != 1 || mine.UsedBy[0].Num != 1 {
		t.Errorf("@github (global): %+v", mine)
	}
	if hidden == nil || hidden.Source != "vmchamp" || !hidden.Vmchamps || hidden.HiddenBy != "global" || hidden.Description == "" || len(hidden.UsedBy) != 0 {
		t.Errorf("@github (vmchamp): %+v", hidden)
	}
	if https == nil || https.Kind != "ports" || len(https.Holds) == 0 || len(https.UsedBy) != 2 {
		t.Errorf("@https: %+v", https)
	}
	if v.Name != p.Name || v.RulesFile == "" || v.GlobalFile == "" {
		t.Errorf("head: %+v", v)
	}

	out.Reset()
	if err := groupsJSON(context.Background(), &out, p, []string{"@github"}); err != nil {
		t.Fatal(err)
	}
	v = unattendedGroupsOut{}
	json.Unmarshal(out.Bytes(), &v)
	if len(v.Groups) != 2 || v.Groups[0].Live == nil || v.Groups[1].Live != nil || !v.Groups[1].Hidden {
		t.Errorf("@github: %s", out.String())
	}
	if err := groupsJSON(context.Background(), &out, p, []string{"@nope"}); err == nil || !strings.Contains(err.Error(), "no group @nope") {
		t.Errorf("@nope: %v", err)
	}
}

// unattended filter: the rules with their comments (the host's own
// file), errors with what netd goes by, the hidden group's warning.
func TestUnattendedFilter(t *testing.T) {
	p := netProject(t, hidingRules+"allow bad host!\n")
	writeGlobalGroups(t, hidingGroups)
	var out bytes.Buffer
	if err := filterJSON(context.Background(), &out, p); err != nil {
		t.Fatal(err)
	}
	var v unattendedFilterOut
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err, out.String())
	}
	if len(v.Rules) != 2 || v.Rules[0].Comment != "for the mirror" || v.Rules[0].Line != 1 || v.Rules[0].Words == "" || v.Rules[1].Comment != "" {
		t.Errorf("rules: %+v", v.Rules)
	}
	if len(v.Errors) != 1 || v.Errors[0].File != "rules" || v.Errors[0].Line != 3 || len(v.GoesBy) != 1 || v.LastGood["rules"] == "" {
		t.Errorf("errors: %+v, goes by %q, last good %v", v.Errors, v.GoesBy, v.LastGood)
	}
	if !strings.Contains(strings.Join(v.Warnings, "\n"), "hides vmchamp's @github") {
		t.Errorf("warnings: %q", v.Warnings)
	}
	if !strings.Contains(strings.Join(v.GroupsUsed, " "), "@github") || v.Timed == nil || v.SharedHosts == nil {
		t.Errorf("out: %s", out.String())
	}
}

// vmchamp-info filter test and filter, through the bridge, say that
// the deciding rule's group hides one of vmchamp's, as on the host.
func TestNetViewHidden(t *testing.T) {
	p := netProject(t, hidingRules)
	writeGlobalGroups(t, hidingGroups)
	got, err := netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: "git.example"})
	if err != nil {
		t.Fatal(err)
	}
	var tv guest.NetTest
	json.Unmarshal([]byte(got), &tv)
	if !strings.Contains(strings.Join(tv.Warnings, "\n"), "hides vmchamp's @github") {
		t.Errorf("test git.example: %s", got)
	}
	// Decided by another rule: no word of it.
	got, _ = netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: "example.com"})
	if strings.Contains(got, "hides") {
		t.Errorf("test example.com: %s", got)
	}
	got, _ = netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetRules})
	if !strings.Contains(got, "hides vmchamp's @github") {
		t.Errorf("rules: %s", got)
	}
}
