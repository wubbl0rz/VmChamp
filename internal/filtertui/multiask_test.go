package filtertui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/asks"
)

// multiEnv has three open asks, oldest first.
func multiEnv() *fakeEnv {
	env := askEnv()
	env.more = []*asks.Ask{
		{Rule: "allow name/https crates.io:@https", Why: "cargo build", Asked: now.Add(time.Second), State: asks.Open},
		{Rule: "allow name/https registry-1.docker.io:@https", Why: "docker pull", Asked: now.Add(2 * time.Second), State: asks.Open},
	}
	return env
}

// Every open ask is on top of the blocked pane, marked; each is decided
// on its own and one Ctrl+S answers all of them.
func TestSeveralAsksSaveOnce(t *testing.T) {
	env := multiEnv()
	m, c := clockModel(t, env)
	v := ansiStrip(m.View())
	for _, a := range env.all() {
		if !strings.Contains(v, a.Rule) {
			t.Fatalf("%s not shown:\n%s", a.Rule, v)
		}
	}
	if strings.Count(v, "asked  allow") != 3 {
		t.Fatalf("not each marked asked:\n%s", v)
	}
	for k := range 3 {
		if vis := m.visible(BlockedPane); vis[k] != askRow(k) {
			t.Fatalf("row %d is %d, want ask %d", k, vis[k], k)
		}
	}
	// The second ask: its why in the hint.
	m, _ = press(m, "down")
	if !strings.Contains(ansiStrip(m.View()), "why (from the agent): cargo build") {
		t.Fatal("the second ask's why is not in the hint")
	}
	m, _ = press(m, "up")
	// First: until stop. It goes from the list, the cursor is on the next.
	m, _ = press(m, "enter", "enter")
	if a := m.askOf(m.at(BlockedPane)); a == nil || a.Rule != env.more[0].Rule {
		t.Fatalf("after the first answer the cursor is on %+v", a)
	}
	// The next slid under the cursor: Enter waits a moment (enterGuard).
	if m, _ = press(m, "enter"); m.achoice.on {
		t.Fatal("Enter at once on the ask that slid under the cursor")
	}
	// Second: always. Third: deny (d does not wait: it only stages a no).
	c.t = c.t.Add(2 * enterGuard)
	m, _ = press(m, "enter", "down", "enter", "d")
	if env.decided != 0 || env.writes != 0 {
		t.Fatal("decided before Ctrl+S")
	}
	m, _ = press(m, "ctrl+s")
	if env.decided != 3 || env.writes != 1 {
		t.Fatalf("one save: %d decided, %d writes", env.decided, env.writes)
	}
	if env.ask.State != asks.Allowed || !env.ask.UntilStop || env.more[0].State != asks.Allowed || env.more[0].UntilStop || env.more[1].State != asks.Denied {
		t.Fatalf("answers: %+v %+v %+v", env.ask, env.more[0], env.more[1])
	}
	if !strings.Contains(string(env.file), "pypi.org:@https  # asked by myproj · until stop\n") ||
		!strings.Contains(string(env.file), "crates.io:@https  # asked by myproj\n") || strings.Contains(string(env.file), "docker") {
		t.Fatalf("rules file:\n%s", env.file)
	}
	if len(m.shownAsks()) != 0 {
		t.Fatalf("asks still shown: %+v", m.shownAsks())
	}
}

// A lists every ask again, each with what it opens and the agent's why,
// before anything is staged; Enter there allows all, until stop.
func TestAllowAllAsked(t *testing.T) {
	env := multiEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "A")
	if !m.all.on {
		t.Fatalf("no dialog: %q", m.warnText)
	}
	d := ansiStrip(m.allDialog())
	for _, a := range env.all() {
		if !strings.Contains(d, a.Rule) || !strings.Contains(d, a.Why) {
			t.Fatalf("the dialog lacks %s (%s):\n%s", a.Rule, a.Why, d)
		}
	}
	if len(m.answers) != 0 {
		t.Fatal("staged before the confirmation")
	}
	m, _ = press(m, "enter", "ctrl+s")
	for _, a := range env.all() {
		if a.State != asks.Allowed || !a.UntilStop {
			t.Fatalf("not allowed until stop: %+v", a)
		}
	}
	if strings.Count(string(env.file), "# asked by myproj · until stop") != 3 {
		t.Fatalf("rules file:\n%s", env.file)
	}
}

// Esc and "back" stage nothing.
func TestAllowAllBack(t *testing.T) {
	for _, keys := range [][]string{{"A", "esc"}, {"A", "down", "down", "enter"}, {"A", "up", "enter"}} {
		env := multiEnv()
		m := newModel(t, env, BlockedPane)
		m, _ = press(m, keys...)
		if m.all.on || len(m.answers) != 0 || m.Dirty() {
			t.Fatalf("%q: dialog %v, answers %+v", keys, m.all.on, m.answers)
		}
	}
}

// An ask that came in while the dialog was open (not listed in it): A's
// Enter stages nothing at all, not even the asks listed.
func TestAllowAllAskArrives(t *testing.T) {
	env := multiEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "A")
	env.more = append(env.more, &asks.Ask{Rule: "allow name/https evil.example:@https", Why: "x", Asked: now.Add(time.Minute), State: asks.Open})
	mm, _ := m.Update(tickMsg(now))
	m = mm.(Model)
	m, _ = press(m, "enter")
	if len(m.answers) != 0 || slices.ContainsFunc(texts(m), func(s string) bool { return strings.Contains(s, "evil") }) {
		t.Fatalf("staged after the asks changed: %+v %q", m.answers, texts(m))
	}
	if !strings.Contains(m.warnText, "changed") {
		t.Fatalf("warning %q", m.warnText)
	}
	// An ask whose why changed (dropped at a stop, asked again) as well.
	env = multiEnv()
	m = newModel(t, env, BlockedPane)
	m, _ = press(m, "A")
	env.more[0].Why = "something else"
	mm, _ = m.Update(tickMsg(now))
	m, _ = press(mm.(Model), "enter")
	if len(m.answers) != 0 {
		t.Fatal("staged after a why changed")
	}
}

// A wide ask (by now) is listed as skipped and stays open; the others are
// allowed.
func TestAllowAllSkipsWide(t *testing.T) {
	env := multiEnv()
	env.more[1].Rule = "allow ip/tcp @pypi:@allports"
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "A")
	if d := ansiStrip(m.allDialog()); !strings.Contains(d, "skipped") {
		t.Fatalf("the wide ask is not marked skipped:\n%s", d)
	}
	m, _ = press(m, "down", "enter", "ctrl+s")
	if env.ask.State != asks.Allowed || env.more[0].State != asks.Allowed || env.more[1].State != asks.Open {
		t.Fatalf("answers: %+v %+v %+v", env.ask, env.more[0], env.more[1])
	}
	if strings.Contains(string(env.file), "@pypi:@allports") {
		t.Fatalf("the wide rule was written:\n%s", env.file)
	}
}

// The dialog lists every ask or opens not at all: a low window gets one
// line per ask, a lower one a warning.
func TestAllowAllWindowTooLow(t *testing.T) {
	env := askEnv()
	for i := range asks.MaxOpen - 1 {
		env.more = append(env.more, &asks.Ask{Rule: fmt.Sprintf("allow name/https a%d.example:@https", i), Why: "w", Asked: now.Add(time.Duration(i+1) * time.Second), State: asks.Open})
	}
	m := newModel(t, env, BlockedPane)
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	m, _ = press(mm.(Model), "A")
	if !m.all.on || !m.all.compact {
		t.Fatalf("30 lines: dialog %v compact %v, %q", m.all.on, m.all.compact, m.warnText)
	}
	d := ansiStrip(m.allDialog())
	for _, a := range env.all() {
		if !strings.Contains(d, a.Rule) {
			t.Fatalf("compact dialog lacks %s:\n%s", a.Rule, d)
		}
	}
	mm, _ = m.Update(tea.WindowSizeMsg{Width: 160, Height: 12})
	m, _ = press(mm.(Model), "esc", "A")
	if m.all.on || !strings.Contains(m.warnText, "too small") {
		t.Fatalf("12 lines: dialog %v, %q", m.all.on, m.warnText)
	}
}

// A staged answer is to the ask the user saw: dropped (the machine
// stopped) and asked again, the answer goes and the new ask shows.
func TestAnswerToAskSeenOnly(t *testing.T) {
	env := askEnv()
	m := newModel(t, env, BlockedPane)
	m, _ = press(m, "d")
	if len(m.answers) != 1 {
		t.Fatal("not staged")
	}
	env.ask.Asked, env.ask.Why = now.Add(time.Minute), "asked again"
	mm, _ := m.Update(tickMsg(now))
	m = mm.(Model)
	if len(m.answers) != 0 || len(m.shownAsks()) != 1 {
		t.Fatalf("answers %+v, shown %+v", m.answers, m.shownAsks())
	}
	m, _ = press(m, "ctrl+s")
	if env.decided != 0 || env.ask.State != asks.Open {
		t.Fatalf("the old answer decided the new ask: %+v", env.ask)
	}
}
