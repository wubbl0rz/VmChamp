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
	in := &Info{Name: "m", Backend: "vm", Kernel: InfoKernelOwn, Version: "v1"}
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

// vmchamp-info's theme, as the prompt's: the one Setup recorded (the
// config's), else VMCHAMP_THEME, else the one vmchamp start remembered
// (ThemeFile), else dark; never auto (that would ask the terminal).
func TestInfoTheme(t *testing.T) {
	defer ui.SetTheme(ui.ThemeAuto)
	for _, c := range []struct{ rec, env, file, want string }{
		{"theme=light\n", "dark", "dark\n", ui.ThemeLight},
		{"theme=dark\n", "light", "light\n", ui.ThemeDark},
		{"theme=\n", "light", "dark\n", ui.ThemeLight},
		{"", "dark", "light\n", ui.ThemeDark},
		{"theme=pink\n", "", "light\n", ui.ThemeLight},
		{"", "pink", "light", ui.ThemeLight},
		{"", "", " dark \n", ui.ThemeDark},
		{"", "", "pink\n", ui.ThemeDark},
		{"", "", "-", ui.ThemeDark},
		{"theme=pink\n", "", "-", ui.ThemeDark},
	} {
		t.Setenv(ui.ThemeEnv, c.env)
		fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: "name=m\nnetwork=filtered\n" + c.rec, ThemeFile: c.file})
		if got := Theme(); got != c.want {
			t.Errorf("%+v: %q, want %q", c, got, c.want)
		}
	}
	t.Setenv(ui.ThemeEnv, "")
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, InfoFile: "name=m\nnetwork=filtered\ntheme=light\n"})
	ui.SetTheme(Theme())
	in := &Info{Name: "m", Backend: "vm", Kernel: InfoKernelOwn, Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, true)
	if !strings.Contains(b.String(), "    network     \x1b[01;38;5;172mfiltered\x1b[0m · rules") {
		t.Errorf("light:\n%q", b.String())
	}
}
