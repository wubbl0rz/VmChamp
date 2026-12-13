package filtertui

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/asks"
)

func askEnv() *fakeEnv {
	return &fakeEnv{file: []byte(sample), ask: &asks.Ask{Rule: "allow name/https pypi.org:@https", Why: "pip install requests", Asked: now, State: asks.Open}}
}

// The ask shows on top of the blocked pane, marked, its why in the hint
// as the agent's words.
func TestAskShownOnTop(t *testing.T) {
	m := newModel(t, askEnv(), BlockedPane)
	if m.at(BlockedPane) != askRow(0) {
		t.Fatalf("first row of blocked: %d, want the ask", m.at(BlockedPane))
	}
	v := ansiStrip(m.View())
	if !strings.Contains(v, "asked") || !strings.Contains(v, "allow name/https pypi.org:@https") {
		t.Fatalf("the ask is not shown:\n%s", v)
	}
	if !strings.Contains(v, "why (from the agent): pip install requests") {
		t.Fatalf("the why is not shown as the agent's:\n%s", v)
	}
}

// Enter, the first choice: the rule is staged noted "until stop"; only
// Ctrl+S writes it and then the answer.
func TestAskAllowUntilStop(t *testing.T) {
	env := askEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "enter")
	if !strings.Contains(ansiStrip(m.View()), "allow until the machine stops") {
		t.Fatal("no choice shown")
	}
	m, _ = press(m, "enter")
	if env.decided != 0 || env.writes != 0 {
		t.Fatal("decided before Ctrl+S")
	}
	if !m.Dirty() {
		t.Fatal("not dirty after an allow")
	}
	m, _ = press(m, "ctrl+s")
	if env.decided != 1 || env.ask.State != asks.Allowed || !env.ask.UntilStop {
		t.Fatalf("ask after save: %+v", env.ask)
	}
	if !strings.Contains(string(env.file), "allow name/https pypi.org:@https  # asked by myproj · until stop") {
		t.Fatalf("rules file:\n%s", env.file)
	}
	if isAskRow(m.at(BlockedPane)) {
		t.Fatal("the ask still shows")
	}
}

func TestAskAllowAlways(t *testing.T) {
	env := askEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "enter", "down", "enter", "ctrl+s")
	if env.ask.State != asks.Allowed || env.ask.UntilStop {
		t.Fatalf("ask after save: %+v", env.ask)
	}
	if !strings.Contains(string(env.file), "allow name/https pypi.org:@https  # asked by myproj\n") {
		t.Fatalf("rules file:\n%s", env.file)
	}
}

// d denies: no rule, the answer on Ctrl+S; quitting without saving
// leaves the ask open.
func TestAskDeny(t *testing.T) {
	env := askEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "d")
	if !m.Dirty() {
		t.Fatal("a denial is not a change")
	}
	m, quit := press(m, "q", "n")
	if !quit || env.decided != 0 || env.ask.State != asks.Open {
		t.Fatalf("discarded: quit %v, ask %+v", quit, env.ask)
	}
	m = newModel(t, env, BlockedPane)
	m, _ = press(m, "d", "ctrl+s")
	if env.ask.State != asks.Denied || env.writes != 0 {
		t.Fatalf("denied: ask %+v, rules writes %d", env.ask, env.writes)
	}
}

// An allow whose rule went again before the save answers nothing.
func TestAskAllowRuleDeleted(t *testing.T) {
	env := askEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "enter", "down", "enter", "tab", "end", "d", "ctrl+s")
	if env.decided != 0 || env.ask.State != asks.Open {
		t.Fatalf("ask %+v after its rule went", env.ask)
	}
}
