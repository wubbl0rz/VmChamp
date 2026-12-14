package ui

import (
	"strconv"
	"strings"
	"testing"
)

// A warning stands in yellow instead of the note, and below the rows while
// the row is chosen; unlike Unusable, the form saves.
func TestFormWarn(t *testing.T) {
	on := false
	f := newForm([]Row{
		{Label: "a", Value: func() string { return "x" }, Move: func(int) {}},
		{Label: "login", Value: func() string { return strconv.FormatBool(on) },
			Note: func() string { return "a note" },
			Move: func(int) { on = !on },
			Warn: func() string {
				if on {
					return "no login yet: log in"
				}
				return ""
			}},
	})
	f.width = 80
	f.key("down")
	if fr := strings.Join(f.frame(false), "\n"); strings.Contains(fr, "no login yet") || !strings.Contains(fr, "a note") {
		t.Errorf("a warning while off:\n%s", fr)
	}
	f.key("right")
	fr := f.frame(false)
	if line := fr[1]; !strings.Contains(line, "no login yet: log in") || strings.Contains(line, "a note") {
		t.Errorf("warned row drawn as %q", line)
	}
	if n := strings.Count(strings.Join(fr, "\n"), "no login yet: log in"); n != 2 {
		t.Errorf("warning %d times, want beside the row and below the rows:\n%s", n, strings.Join(fr, "\n"))
	}
	f.key("up")
	if n := strings.Count(strings.Join(f.frame(false), "\n"), "no login yet: log in"); n != 1 {
		t.Errorf("warning %d times with another row chosen, want beside its row only", n)
	}
	f.key("down")
	f.key("enter") // to the buttons
	if !f.onButtons || !f.key("enter") {
		t.Error("a warned value does not save")
	}
}
