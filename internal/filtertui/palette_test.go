package filtertui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// paletteView is the editor's view of sample with blocks, in 256
// colours, of the dark terminal or the light one (ui's theme and the
// palette, as Run sets them).
func paletteView(t *testing.T, light bool) string {
	t.Helper()
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	theme := ui.ThemeDark
	if light {
		theme = ui.ThemeLight
	}
	ui.SetTheme(theme)
	usePalette(ui.Light())
	t.Cleanup(func() {
		lipgloss.SetColorProfile(old)
		ui.SetTheme(ui.ThemeAuto)
		usePalette(false)
	})
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{{Target: "evil.example.com:443", Kinds: []string{"https"}, Count: 3, First: now.Add(-300e9), Last: now.Add(-90e9), Allow: "allow name/https evil.example.com:@https"}}}
	m, _ := press(newModel(t, env, RulesPane), "down")
	v := m.View()
	if dir := os.Getenv("VMCHAMP_TUI_PREVIEW"); dir != "" {
		// For a picture of both: the view as the terminal gets it.
		os.WriteFile(filepath.Join(dir, theme+".ans"), []byte(v), 0o644)
	}
	return v
}

// The light palette: the dark one stays as it was (selection 237, grey
// 245, the mode filtered's 221); on a light terminal the selection is
// light (253), grey darker (243), the mode's colour the prompt's light
// one (172), none of the dark-only colours left.
func TestLightPalette(t *testing.T) {
	sgr := func(fg bool, c string) string {
		if fg {
			return "38;5;" + c + "m"
		}
		return "48;5;" + c + "m"
	}
	dark := paletteView(t, false)
	for _, want := range []string{sgr(false, "237"), sgr(true, "245"), sgr(true, ui.ModeColor("filtered", false))} {
		if !strings.Contains(dark, want) {
			t.Errorf("dark: no %q", want)
		}
	}
	if darkPalette != (palette{red: "203", grey: "245", warn: "215", selBg: "237"}) {
		t.Errorf("the dark palette changed: %+v", darkPalette)
	}
	light := paletteView(t, true)
	for _, want := range []string{sgr(false, "253"), sgr(true, "243"), sgr(true, ui.ModeColor("filtered", true))} {
		if !strings.Contains(light, want) {
			t.Errorf("light: no %q", want)
		}
	}
	for _, not := range []string{sgr(false, "237"), sgr(true, "245"), sgr(true, "203"), sgr(true, "215"), sgr(true, ui.ModeColor("filtered", false))} {
		if strings.Contains(light, not) {
			t.Errorf("light: the dark %q", not)
		}
	}
	if ui.ModeColor("filtered", true) != "172" {
		t.Errorf("the prompt's light filtered is %s", ui.ModeColor("filtered", true))
	}
	// Every colour of the light palette differs from the dark one's.
	if lightPalette.red == darkPalette.red || lightPalette.grey == darkPalette.grey ||
		lightPalette.warn == darkPalette.warn || lightPalette.selBg == darkPalette.selBg {
		t.Errorf("light %+v, dark %+v", lightPalette, darkPalette)
	}
}
