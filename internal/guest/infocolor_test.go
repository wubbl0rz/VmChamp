package guest

import (
	"bytes"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// On a terminal the mode is in its color (ui.Mode); else, and in JSON,
// plain.
func TestWriteInfoColor(t *testing.T) {
	ui.SetTheme(ui.ThemeDark)
	defer ui.SetTheme(ui.ThemeAuto)
	in := &Info{Name: "m", Backend: "vm", Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, true)
	if !strings.Contains(b.String(), "    network     \x1b[01;38;5;221mfiltered\x1b[0m · rules") {
		t.Errorf("colored:\n%q", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, true)
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("json colored:\n%q", b.String())
	}
}

// The theme Setup recorded (the config's) colors vmchamp-info: theme
// light the light colors; none or garbage is auto.
func TestInfoTheme(t *testing.T) {
	defer ui.SetTheme(ui.ThemeAuto)
	for rec, want := range map[string]string{
		"theme=light\n": ui.ThemeLight,
		"theme=dark\n":  ui.ThemeDark,
		"theme=\n":      ui.ThemeAuto,
		"theme=pink\n":  ui.ThemeAuto,
		"":              ui.ThemeAuto,
	} {
		fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: "name=m\nnetwork=filtered\n" + rec})
		if got := Theme(); got != want {
			t.Errorf("%q: %q, want %q", rec, got, want)
		}
	}
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: "name=m\nnetwork=filtered\ntheme=light\n"})
	ui.SetTheme(Theme())
	in := &Info{Name: "m", Backend: "vm", Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, true)
	if !strings.Contains(b.String(), "    network     \x1b[01;38;5;172mfiltered\x1b[0m · rules") {
		t.Errorf("light:\n%q", b.String())
	}
}
