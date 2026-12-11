package ui

import (
	"strings"
	"testing"
)

// The banner runs through the logo's gradient: 24-bit with truecolor,
// else the 256-color cube; the cup orange (top) to gold (foot).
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
	// The name beside the cup's lower three lines: the rim alone on top,
	// the foot beside the name's last line.
	lines := strings.Split(tc, "\n")
	if len(lines) < 5 || strings.Contains(lines[1], "┬") || !strings.Contains(lines[1], "┌─────┐") ||
		!strings.Contains(lines[2], "╰╮ 1 ╭╯") || !strings.Contains(lines[2], "┬") ||
		!strings.Contains(lines[4], "═╧═") || !strings.Contains(lines[4], "┴") {
		t.Errorf("name not flush with the foot:\n%s", tc)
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

// The logo's colours on a dark terminal, darker ones on a light one
// (readable on white).
func TestLogoStops(t *testing.T) {
	if d := LogoStops(false); d != [3]RGB{{0xf0, 0x96, 0x48}, {0xe8, 0xa8, 0x44}, {0xfc, 0xd2, 0x3c}} {
		t.Errorf("dark %v", d)
	}
	if l := LogoStops(true); l != [3]RGB{{0xc2, 0x41, 0x0c}, {0xcf, 0x5a, 0x06}, {0xad, 0x63, 0x00}} {
		t.Errorf("light %v", l)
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
