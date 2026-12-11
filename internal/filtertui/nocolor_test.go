package filtertui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// noColor sets up NO_COLOR as Run does: the view's colours off, the
// Ascii profile termenv picks for NO_COLOR, then keepAttributes.
func noColor(t *testing.T, term string) {
	t.Helper()
	old := lipgloss.ColorProfile()
	oc := ui.SetColor(false)
	t.Cleanup(func() { lipgloss.SetColorProfile(old); ui.SetColor(oc) })
	lipgloss.SetColorProfile(termenv.Ascii)
	keepAttributes(func(k string) string { return map[string]string{"NO_COLOR": "1", "TERM": term}[k] })
}

var sgr = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// colours are the colour parameters of the SGR sequences in v.
func colours(v string) []string {
	var out []string
	for _, m := range sgr.FindAllStringSubmatch(v, -1) {
		for _, p := range strings.Split(m[1], ";") {
			if n, err := strconv.Atoi(p); err == nil && (n >= 30 && n <= 49 || n >= 90 && n <= 107) {
				out = append(out, m[0])
			}
		}
	}
	return out
}

// With NO_COLOR the cursor row shows (reverse video; termenv's Ascii
// profile dropped it), and nothing is coloured: rows, popups, frames.
func TestNoColorKeepsCursor(t *testing.T) {
	noColor(t, "xterm-256color")
	if lipgloss.ColorProfile() != termenv.ANSI {
		t.Fatalf("profile %v", lipgloss.ColorProfile())
	}
	views := map[string]Model{}
	views["rules"] = sized(newModel(t, groupedEnv(), RulesPane), 80, 24)
	views["blocked"] = sized(newModel(t, groupedEnv(), BlockedPane), 80, 24)
	views["choice"], _ = press(views["blocked"], "enter")
	views["groups"], _ = press(views["rules"], "@", "down")
	views["entries"], _ = press(views["rules"], "@", "enter")
	views["edit"], _ = press(views["rules"], "a")
	views["save"], _ = press(views["rules"], "d", "q")
	for name, m := range views {
		v := m.View()
		if c := colours(v); len(c) > 0 {
			t.Errorf("%s: colours %q", name, c)
		}
		if name != "edit" && name != "save" && name != "choice" && !strings.Contains(v, "\x1b[7m") {
			t.Errorf("%s: no reverse row:\n%q", name, v)
		}
	}
}

// TERM=dumb stays plain: no attributes at all.
func TestNoColorDumb(t *testing.T) {
	noColor(t, "dumb")
	if lipgloss.ColorProfile() != termenv.Ascii {
		t.Errorf("profile %v", lipgloss.ColorProfile())
	}
	if v := sized(newModel(t, groupedEnv(), RulesPane), 80, 24).View(); strings.Contains(v, "\x1b[7m") {
		t.Errorf("reverse with TERM=dumb")
	}
}
