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

// A name in the logo's gradient: the logo's colours on a dark terminal,
// darker ones on a light one (readable on white); 24-bit or the
// 256-colour cube; plain without colour.
func TestName(t *testing.T) {
	if d := LogoStops(false); d != [3]RGB{{0xe9, 0x1a, 0xe0}, {0x96, 0x59, 0xe3}, {0x15, 0xcf, 0xf1}} {
		t.Errorf("dark %v", d)
	}
	if l := LogoStops(true); l != [3]RGB{{0xc4, 0x16, 0x9e}, {0x74, 0x45, 0xcc}, {0x0b, 0x87, 0xa8}} {
		t.Errorf("light %v", l)
	}
	got := nameGradient("abc", LogoStops(false), "truecolor")
	want := bold + "\033[38;2;233;26;224ma" + bold + "\033[38;2;150;89;227mb" + bold + "\033[38;2;21;207;241mc" + reset
	if got != want {
		t.Errorf("truecolor %q", got)
	}
	if got := nameGradient("abc", LogoStops(false), ""); strings.Contains(got, "38;2;") || !strings.Contains(got, "38;5;") {
		t.Errorf("256 %q", got)
	}
	if nameGradient("", LogoStops(true), "") != "" {
		t.Error("empty name")
	}
	old := SetColor(false)
	defer SetColor(old)
	if Name("myproj") != "myproj" {
		t.Errorf("without colour %q", Name("myproj"))
	}
}
