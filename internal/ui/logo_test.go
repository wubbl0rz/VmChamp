package ui

import (
	"strings"
	"testing"
)

// The banner's name runs through the logo's gradient: 24-bit colors
// from its orange to its gold when the terminal takes them, else the
// 256-color cube; the cup holds a 1 and runs orange (top) to gold
// (foot), a line a step.
func TestLogo(t *testing.T) {
	old := color
	color = true
	defer func() { color = old }()
	tc := logo("truecolor")
	for _, want := range []string{
		"\033[38;2;240;150;72m┌─────┐", // top: the orange
		"╰╮ 1 ╭╯",
		"\033[38;2;252;210;60m  ═╧═", // foot: the gold
	} {
		if !strings.Contains(tc, want) {
			t.Errorf("truecolor banner lacks %q:\n%q", want, tc)
		}
	}
	if strings.Contains(tc, ">_") || strings.Contains(tc, "★") || strings.Contains(tc, "every round") {
		t.Errorf("old banner: %q", tc)
	}
	if c := logo(""); strings.Contains(c, "38;2;") || !strings.Contains(c, "38;5;") {
		t.Errorf("without COLORTERM: no 256-color fallback:\n%q", c)
	}
	if got := logoSGR(1, "truecolor"); got != "\033[38;2;252;210;60m" {
		t.Errorf("end of the gradient: %q", got)
	}
}

// A name in the logo's gradient: the logo's colours on a dark terminal,
// darker ones on a light one (readable on white); 24-bit or the
// 256-colour cube; plain without colour.
func TestName(t *testing.T) {
	if d := LogoStops(false); d != [3]RGB{{0xf0, 0x96, 0x48}, {0xe8, 0xa8, 0x44}, {0xfc, 0xd2, 0x3c}} {
		t.Errorf("dark %v", d)
	}
	if l := LogoStops(true); l != [3]RGB{{0xc2, 0x41, 0x0c}, {0xcf, 0x5a, 0x06}, {0xad, 0x63, 0x00}} {
		t.Errorf("light %v", l)
	}
	got := nameGradient("abc", LogoStops(false), "truecolor")
	want := bold + "\033[38;2;240;150;72ma" + bold + "\033[38;2;232;168;68mb" + bold + "\033[38;2;252;210;60mc" + reset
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

// TestGradient256: the nearest of the 256-color cube, also for a channel
// between 48 and 114 (nearer the cube's 95 than its 0).
func TestGradient256(t *testing.T) {
	for _, c := range []struct {
		rgb  RGB
		want string
	}{
		{RGB{0xc2, 0x41, 0x0c}, "130"}, // rust orange: #af5f00, not 124 #af0000
		{RGB{0xf0, 0x96, 0x48}, "209"}, // the fur's orange: #ff875f
		{RGB{47, 48, 114}, "23"},       // 0, 95, 95
		{RGB{0, 0, 115}, "18"},         // 0, 0, 135
	} {
		if got := GradientSGR([3]RGB{c.rgb, c.rgb, c.rgb}, 0, ""); got != "\033[38;5;"+c.want+"m" {
			t.Errorf("%v: %q, want %s", c.rgb, got, c.want)
		}
	}
}
