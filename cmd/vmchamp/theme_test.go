package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The config's theme dark or light goes into the machine's record (the
// prompt and vmchamp-info take it); auto records none.
func TestSetupOfTheme(t *testing.T) {
	defer ui.SetTheme(ui.ThemeAuto)
	p := &project.Project{Name: "app", User: "dev"}
	m := &engine.Machine{Backend: engine.BackendVM, Labels: map[string]string{}}
	for setting, want := range map[string]string{ui.ThemeAuto: "", ui.ThemeDark: "dark", ui.ThemeLight: "light"} {
		ui.SetTheme(setting)
		if got := setupOf(p, &settings.Settings{}, m, "key", nil).Theme; got != want {
			t.Errorf("%s: %q, want %q", setting, got, want)
		}
	}
}

// start's ssh sends the theme it found (SendEnv, the value in ssh's
// environment, an old one replaced) and remembers it in the machine in
// the same session, before the shell (plan.RememberTheme); neither when
// it is not known.
func TestSSHArgsTheme(t *testing.T) {
	env := []string{"HOME=/h", "VMCHAMP_THEME=dark", "TERM=xterm"}
	argv, got := sshArgs("/c", "app", "exec sh", "light", env)
	if want := []string{"ssh", "-F", "/c", "-t", "-o", "SendEnv=VMCHAMP_THEME", "app", plan.RememberTheme("light") + "exec sh"}; !slices.Equal(argv, want) {
		t.Errorf("argv %q, want %q", argv, want)
	}
	if want := []string{"HOME=/h", "TERM=xterm", "VMCHAMP_THEME=light"}; !slices.Equal(got, want) {
		t.Errorf("env %q, want %q", got, want)
	}
	if env[1] != "VMCHAMP_THEME=dark" {
		t.Errorf("the host's env changed: %q", env)
	}
	if !strings.Contains(argv[len(argv)-1], plan.ThemeFile) {
		t.Errorf("not remembered: %q", argv[len(argv)-1])
	}
	argv, got = sshArgs("/c", "app", "exec sh", "", env)
	if strings.Contains(strings.Join(argv, " "), "SendEnv") || argv[len(argv)-1] != "exec sh" || !slices.Equal(got, env) {
		t.Errorf("unknown theme: %q %q", argv, got)
	}
}

// In a machine (inGuest) ui's theme is never auto: nothing there asks
// the terminal.
func TestGuestThemeNotAuto(t *testing.T) {
	defer ui.SetTheme(ui.ThemeAuto)
	t.Setenv(ui.ThemeEnv, "")
	guestTheme()
	if s := ui.ThemeSetting(); s != ui.ThemeDark && s != ui.ThemeLight {
		t.Errorf("theme %q in a machine", s)
	}
	if !inGuest["guest"] {
		t.Error("vmchamp-info's command not inGuest")
	}
}
