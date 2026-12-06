package ui

import (
	"strings"
	"testing"
)

// The banner's name runs through the logo's gradient: 24-bit colors
// from its magenta to its cyan when the terminal takes them, else the
// 256-color cube; the cup holds a prompt.
func TestLogo(t *testing.T) {
	old := color
	color = true
	defer func() { color = old }()
	tc := logo("truecolor")
	for _, want := range []string{">_", "\033[38;2;232;14;218m", "38;2;"} {
		if !strings.Contains(tc, want) {
			t.Errorf("truecolor banner lacks %q:\n%q", want, tc)
		}
	}
	if strings.Contains(tc, "★") || strings.Contains(tc, "every round") {
		t.Errorf("old banner: %q", tc)
	}
	if c := logo(""); strings.Contains(c, "38;2;") || !strings.Contains(c, "38;5;") {
		t.Errorf("without COLORTERM: no 256-color fallback:\n%q", c)
	}
	if got := logoSGR(1, "truecolor"); got != "\033[38;2;21;207;241m" {
		t.Errorf("end of the gradient: %q", got)
	}
}
