package filtertui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
)

// clock is a test clock that moves only when told.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// clockModel is newModel on the blocked pane with the clock c.
func clockModel(t *testing.T, env *fakeEnv) (Model, *clock) {
	t.Helper()
	c := &clock{now}
	m, err := New(Config{Name: "myproj", Mode: "filtered", Running: true, Template: "# template\n", Fixed: srcs, Focus: BlockedPane, Now: c.now}, env)
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	return mm.(Model), c
}

const (
	mirrorAllow = "allow name/https pypi-mirror.org:@https"
	evilAllow   = "allow name/https evil.example.com:@https"
)

func mirrorEnv() *fakeEnv {
	return &fakeEnv{file: []byte(sample), blks: []blocks.Target{
		{Target: "pypi-mirror.org", Allow: mirrorAllow, Count: 1, Last: now.Add(-time.Minute)},
	}}
}

// FLT-1: a block the machine makes arrive (newest first) does not move
// another row under the cursor: Enter allows the row the user looked at,
// and the flash names it.
func TestCursorStaysOnRowWhenBlockArrives(t *testing.T) {
	env := mirrorEnv()
	m, _ := clockModel(t, env)
	env.blks = append(env.blks, blocks.Target{Target: "evil.example.com", Allow: evilAllow, Count: 1, Last: now})
	mm, _ := m.Update(BlocksChanged{})
	m = mm.(Model)
	if id := m.blockedID(); id != "block pypi-mirror.org "+mirrorAllow {
		t.Fatalf("cursor on %q after a new block", id)
	}
	m, _ = press(m, "enter")
	if slices.Contains(texts(m), evilAllow) || !slices.Contains(texts(m), mirrorAllow) {
		t.Fatalf("staged %q", texts(m))
	}
	if m.flash != "added: "+mirrorAllow {
		t.Errorf("flash %q, want the rule named", m.flash)
	}
}

// FLT-1: the machine's ask turns up on top while the cursor is on a
// block: the cursor stays on the block; after Enter allowed it, the ask
// slid under the cursor, and Enter at once does nothing (no Enter Enter
// into the ask's allow).
func TestAskArrivesEnterEnterNoAllow(t *testing.T) {
	env := mirrorEnv()
	m, c := clockModel(t, env)
	env.ask = &asks.Ask{Rule: evilAllow, Why: "tests", Asked: now, State: asks.Open}
	mm, _ := m.Update(tickMsg(now))
	m = mm.(Model)
	if id := m.blockedID(); id != "block pypi-mirror.org "+mirrorAllow {
		t.Fatalf("cursor on %q after the ask came", id)
	}
	m, _ = press(m, "enter", "enter", "enter")
	if m.achoice.on || len(m.answers) != 0 || slices.Contains(texts(m), evilAllow) {
		t.Fatalf("Enter Enter went to the ask: dialog %v, answers %+v, staged %q", m.achoice.on, m.answers, texts(m))
	}
	if !slices.Contains(texts(m), mirrorAllow) {
		t.Fatalf("the block looked at is not staged: %q", texts(m))
	}
	// Once the user had a moment, Enter works on the ask.
	c.t = c.t.Add(2 * enterGuard)
	m, _ = press(m, "enter")
	if !m.achoice.on {
		t.Fatal("Enter after the pause: no ask dialog")
	}
}

// FLT-1: the row under the cursor goes and another takes its place:
// Enter waits a moment, then allows the one now shown.
func TestEnterWaitsAfterRowChanged(t *testing.T) {
	env := mirrorEnv()
	m, c := clockModel(t, env)
	env.blks = []blocks.Target{{Target: "evil.example.com", Allow: evilAllow, Count: 1, Last: now}}
	mm, _ := m.Update(BlocksChanged{})
	m = mm.(Model)
	m, _ = press(m, "enter")
	if slices.Contains(texts(m), evilAllow) || !strings.Contains(m.warnText, "just changed") {
		t.Fatalf("Enter at once: staged %q, warn %q", texts(m), m.warnText)
	}
	c.t = c.t.Add(2 * enterGuard)
	m, _ = press(m, "enter")
	if !slices.Contains(texts(m), evilAllow) || m.flash != "added: "+evilAllow {
		t.Fatalf("Enter after the pause: staged %q, flash %q", texts(m), m.flash)
	}
}
