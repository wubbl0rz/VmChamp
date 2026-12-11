package filtertui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// x in the blocked pane asks, y clears the record at once (not staged);
// n keeps it; the key line lists x there only (F101).
func TestClearBlocks(t *testing.T) {
	env := groupedEnv()
	n := len(env.blks)
	m, _ := press(newModel(t, env, BlockedPane), "x")
	if m.clearing != n || !strings.Contains(m.View(), fmt.Sprintf("Clear the record of %d blocks?", n)) {
		t.Fatalf("x: clearing %d, want %d; view:\n%s", m.clearing, n, m.View())
	}
	m, _ = press(m, "n")
	if m.clearing != 0 || env.cleared != 0 || len(m.blks) != n {
		t.Fatalf("n: clearing %d, cleared %d, blocks %d", m.clearing, env.cleared, len(m.blks))
	}
	m, _ = press(m, "x", "y")
	if env.cleared != 1 || len(m.blks) != 0 || m.Dirty() {
		t.Fatalf("x y: cleared %d, blocks %d, dirty %v", env.cleared, len(m.blks), m.Dirty())
	}
	m, _ = press(m, "x")
	if m.clearing != 0 || m.flash != "nothing recorded" {
		t.Fatalf("x on nothing: clearing %d, flash %q", m.clearing, m.flash)
	}
	if !slices.Contains(m.keys(), keyHelp("x", "clear")) {
		t.Errorf("blocked pane keys miss x clear: %q", m.keys())
	}
	r, _ := press(newModel(t, groupedEnv(), RulesPane), "x")
	if r.clearing != 0 || slices.Contains(r.keys(), keyHelp("x", "clear")) {
		t.Errorf("rules pane: x asked or listed")
	}
}
