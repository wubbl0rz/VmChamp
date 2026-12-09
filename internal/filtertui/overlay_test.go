package filtertui

import (
	"strings"
	"testing"
)

// A popup's edge never lies on a line of the view's frame: it moves a
// line up (or down) from the centre.
func TestOverlayOffRules(t *testing.T) {
	view := strings.Join([]string{"a", "b", "c", "d", "──────────", "f", "g", "h"}, "\n")
	box := "┌──┐\n│x │\n└──┘"
	got := strings.Split(overlay(view, box, 10, 8), "\n")
	// Centred the box takes lines 2-4, its bottom on the rule (4): it
	// goes up to lines 1-3.
	if !strings.Contains(got[1], "┌──┐") || !strings.Contains(got[3], "└──┘") || got[4] != "──────────" {
		t.Errorf("box on the rule:\n%s", strings.Join(got, "\n"))
	}
}
