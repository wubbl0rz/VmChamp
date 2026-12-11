package filtertui

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
)

// A rule there but off (in sample: # allow name/https @npm:@https, as
// a template's suggestions are) is not a staged one: the blocks it
// would allow still show (a new rules file is the template, all its
// suggestions off: the pane stayed empty, blockedfix 2026-12-11).
func TestOffRuleKeepsBlocks(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{
		{Target: "registry.npmjs.org", Kinds: []string{"dns"}, Count: 1, Last: now, Allow: "allow name/https registry.npmjs.org:@https",
			Group: "@npm", GroupAllow: "allow name/https @npm:@https"},
		{Target: "npmjs.com", Kinds: []string{"dns"}, Count: 1, Last: now, Allow: "allow name/https @npm:@https"},
	}}
	m := newModel(t, env, BlockedPane)
	if got := len(m.shownBlocks()); got != 2 {
		t.Fatalf("%d blocks shown, want 2:\n%s", got, ansiStrip(m.View()))
	}
	// Allowing the group turns the off rule on, in its place.
	n := len(m.items)
	m.allowRule(m.shownBlocks()[0], "allow name/https @npm:@https")
	if len(m.items) != n {
		t.Fatalf("rules %q, want the off one on", texts(m))
	}
	on := false
	for _, it := range m.items {
		on = on || !it.Off && it.Text == "allow name/https @npm:@https" && it.Note == "later"
	}
	if !on {
		t.Fatalf("rules %q", texts(m))
	}
	if got := len(m.shownBlocks()); got != 0 {
		t.Fatalf("%d blocks shown after the allow", got)
	}
	m, _ = press(m, "ctrl+s")
	if !strings.Contains(string(env.file), "\nallow name/https @npm:@https  # later\n") {
		t.Fatalf("rules file:\n%s", env.file)
	}
}

// An off rule below the rule that denied the block: on, moved above it.
func TestOffRuleMovedAboveDeny(t *testing.T) {
	file := "deny ip/tcp 10.0.0.5/32:8080\n# allow ip/tcp 10.0.0.5/32:8080\n"
	env := &fakeEnv{file: []byte(file), blks: []blocks.Target{
		{Target: "10.0.0.5:8080", Kinds: []string{"tcp"}, Count: 1, Last: now, Allow: "allow ip/tcp 10.0.0.5/32:8080",
			Rule: 1, RuleText: "deny ip/tcp 10.0.0.5/32:8080"},
	}}
	m := newModel(t, env, BlockedPane)
	m.allow(0)
	if got := strings.Join(texts(m), "|"); got != "allow ip/tcp 10.0.0.5/32:8080|deny ip/tcp 10.0.0.5/32:8080" {
		t.Fatalf("rules %s", got)
	}
}

// Allowing an ask whose rule is there but off adds it on, with the
// ask's note; the answer is recorded as the rule is in force.
func TestAskRuleThereOff(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), ask: &asks.Ask{Rule: "allow name/https @npm:@https", Why: "npm install", Asked: now, State: asks.Open}}
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "enter", "down", "enter", "ctrl+s")
	if !strings.Contains(string(env.file), "\nallow name/https @npm:@https  # asked by myproj\n") {
		t.Fatalf("rules file:\n%s", env.file)
	}
	if env.decided != 1 || env.ask.State != asks.Allowed {
		t.Fatalf("ask after save: %+v", env.ask)
	}
}
