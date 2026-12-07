package ui

import "testing"

// The network modes' colors (the machine's prompt's), only when asked;
// none without a terminal or with NO_COLOR.
func TestMode(t *testing.T) {
	useTheme(t, ThemeDark)
	for mode, want := range map[string]string{
		"internet": "\x1b[01;38;5;114minternet\x1b[0m",
		"filtered": "\x1b[01;38;5;221mfiltered\x1b[0m",
		"closed":   "\x1b[01;38;5;245mclosed\x1b[0m",
		"all":      "\x1b[01;38;5;176mall\x1b[0m",
		"bogus":    "bogus",
	} {
		if got := Mode(mode, true); got != want {
			t.Errorf("Mode(%s) = %q, want %q", mode, got, want)
		}
		if got := Mode(mode, false); got != mode {
			t.Errorf("Mode(%s, off) = %q", mode, got)
		}
	}
	// go test's stdout is no terminal.
	if detect() {
		t.Error("color without a terminal")
	}
	t.Setenv("NO_COLOR", "1")
	if detect() {
		t.Error("color with NO_COLOR")
	}
}
