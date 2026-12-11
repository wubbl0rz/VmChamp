package filtertui

import (
	"strings"
	"testing"
)

// A popup's edge never lies on a line of the view's frame: it gets an
// empty line above its last line (the keys), which stays the last.
func TestOverlayOffRules(t *testing.T) {
	view := strings.Join([]string{"a", "b", "c", "d", "e", "──────────", "g", "h"}, "\n")
	box := "┌──┐\n│x │\n│k │\n└──┘"
	got := strings.Split(overlay(view, box, 10, 8), "\n")
	// Centred, 4 lines take 2-5, the bottom on the rule (5); 5 lines
	// take 1-5, the same; 6 lines take 1-6, edges on b and g.
	want := []string{"a", "┌──┐", "│x │", "│  │", "│  │", "│k │", "└──┘", "h"}
	for i := range want {
		if !strings.Contains(ansiStrip(got[i]), want[i]) {
			t.Errorf("line %d: %q, want %q in it\n%s", i, ansiStrip(got[i]), want[i], strings.Join(got, "\n"))
		}
	}
}
