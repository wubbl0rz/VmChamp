package filtertui

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// colored makes the test's views in colour, of the dark terminal or the
// light one, as on a terminal of 256 colours (COLORTERM colorterm).
func colored(t *testing.T, light bool, colorterm string) {
	t.Helper()
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	theme := ui.ThemeDark
	if light {
		theme = ui.ThemeLight
	}
	ui.SetTheme(theme)
	oldColor := ui.SetColor(true)
	t.Setenv("COLORTERM", colorterm)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(old)
		ui.SetTheme(ui.ThemeAuto)
		ui.SetColor(oldColor)
	})
}

// paletteView is the editor's view of sample with blocks, in colour,
// of the dark terminal or the light one; with pick the picker of the
// network mode open.
func paletteView(t *testing.T, light, pick bool) string {
	t.Helper()
	colored(t, light, "")
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{{Target: "evil.example.com:443", Kinds: []string{"https"}, Count: 3, First: now.Add(-300e9), Last: now.Add(-90e9), Allow: "allow name/https evil.example.com:@https"}}}
	m := newModel(t, env, RulesPane)
	m.cfg.Modes = []string{"all", "internet", "filtered", "closed"}
	m.cfg.ModeNotes = map[string]string{"all": "the internet, the LAN and the host", "internet": "the internet, not the LAN or the host",
		"filtered": "only what the network rules allow", "closed": "no network"}
	m.cfg.SwitchMode = func(string, io.Writer) (string, error) { return "", nil }
	m, _ = press(m, "down")
	if pick {
		m, _ = press(m, "m", "up")
	}
	v := m.View()
	if dir := os.Getenv("VMCHAMP_TUI_PREVIEW"); dir != "" {
		// For a picture: the view as the terminal gets it.
		name := map[bool]string{true: "light", false: "dark"}[light]
		if pick {
			name += "-pick"
		}
		os.WriteFile(filepath.Join(dir, name+".ans"), []byte(v), 0o644)
	}
	return v
}

// The colours are the terminal's (ANSI) beside the mode's: dark and
// light differ only in the mode's colour (and the name's gradient);
// none of the old palette's 256 colours are left; the selection is
// reverse video; deny red, the hint's tags the CLI's.
func TestNoOwnPalette(t *testing.T) {
	for _, pick := range []bool{false, true} {
		dark, light := paletteView(t, false, pick), paletteView(t, true, pick)
		for i, v := range []string{dark, light} {
			// closed's colour is 245 too, on both
			v = strings.ReplaceAll(v, "38;5;"+ui.ModeColor("closed", i == 1)+"mclosed", "")
			// the name's gradient (ui.Name) may fall on one of them (the
			// light orange on 166): it is the logo's, not the old palette
			v = regexp.MustCompile(`\x1b\[1m\x1b\[38;5;\d+m`).ReplaceAllString(v, "")
			for _, c := range []string{"237", "253", "203", "215", "160", "166", "245", "243"} {
				if strings.Contains(v, "5;"+c+"m") {
					t.Errorf("pick %t: the old palette's %s:\n%q", pick, c, v)
				}
			}
			want := []string{"\x1b[7m", "\x1b[31m"} // reverse, ANSI red
			if pick {
				want = want[:1]
			}
			for _, want := range want {
				if !strings.Contains(v, want) {
					t.Errorf("pick %t: no %q:\n%q", pick, want, v)
				}
			}
		}
		if !strings.Contains(dark, "38;5;"+ui.ModeColor("filtered", false)) || !strings.Contains(light, "38;5;"+ui.ModeColor("filtered", true)) {
			t.Errorf("pick %t: not the mode's colours", pick)
		}
		// The same but for the mode's colours and the name's gradient.
		norm := func(v string, light bool) string {
			v = nameColours.ReplaceAllString(v, "NAME") // first: in 256 colours a name's gold may be a mode's
			for _, md := range []string{"all", "internet", "filtered", "closed"} {
				v = strings.ReplaceAll(v, "38;5;"+ui.ModeColor(md, light)+"m", "MODE-"+md)
			}
			return regexp.MustCompile(`38;5;\d+m`).ReplaceAllString(v, "GRAD")
		}
		if norm(dark, false) != norm(light, true) {
			t.Errorf("pick %t: dark and light differ beyond the mode's colours:\n%q\n%q", pick, norm(dark, false), norm(light, true))
		}
	}
	colored(t, false, "")
	m, _ := press(newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane), "down", "down", "down")
	v := m.View()
	for _, want := range []string{"\x1b[1m\x1b[33mwarning:\x1b[0m", "\x1b[1m\x1b[36mCtrl+S\x1b[0m"} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q:\n%q", want, v)
		}
	}
}

// The project's name runs through the logo's gradient: 24-bit with
// COLORTERM truecolor, else the 256-colour cube; plain without colour.
func TestNameGradient(t *testing.T) {
	head := func() string {
		m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
		h, _, _ := strings.Cut(m.View(), "\n")
		return h
	}
	colored(t, false, "truecolor")
	h := head()
	if !strings.Contains(h, "\x1b[1m\x1b[38;2;240;150;72mm") || !strings.Contains(h, "\x1b[38;2;252;210;60mj") {
		t.Errorf("truecolor: %q", h)
	}
	colored(t, true, "truecolor")
	if h := head(); !strings.Contains(h, "\x1b[38;2;194;65;12mm") || !strings.Contains(h, "\x1b[38;2;173;99;0mj") {
		t.Errorf("light: %q", h)
	}
	colored(t, false, "")
	if h := head(); strings.Contains(h, "38;2;") || !strings.Contains(h, "\x1b[38;5;") {
		t.Errorf("no 256-colour fallback: %q", h)
	}
	ui.SetColor(false) // NO_COLOR, not a terminal
	if h := head(); !strings.HasPrefix(h, "myproj") {
		t.Errorf("without colour: %q", h)
	}
}

// nameColours are the name's colours, a bold colour a character (ui.Name).
var nameColours = regexp.MustCompile("\x1b\\[1m\x1b\\[38;5;\\d+m")
