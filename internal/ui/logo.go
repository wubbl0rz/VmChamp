package ui

import (
	"fmt"
	"os"
	"strings"
)

// RGB is a 24-bit color.
type RGB struct{ R, G, B uint8 }

// LogoStops are the logo's gradient, magenta → violet → cyan: on a dark
// terminal the logo's own #e91ae0 → #9659e3 → #15cff1; on a light one
// (light, as Light tells) the same hues darker, #c4169e → #7445cc →
// #0b87a8, readable on white (contrast 5.3, 6.1, 4.2).
func LogoStops(light bool) [3]RGB {
	if light {
		return [3]RGB{{0xc4, 0x16, 0x9e}, {0x74, 0x45, 0xcc}, {0x0b, 0x87, 0xa8}}
	}
	return [3]RGB{{0xe9, 0x1a, 0xe0}, {0x96, 0x59, 0xe3}, {0x15, 0xcf, 0xf1}}
}

// GradientSGR is the SGR sequence of the foreground color at t (0 … 1)
// of the gradient through stops: 24-bit when the terminal says it takes
// that (colorterm, COLORTERM's value, truecolor or 24bit), else the
// nearest of the 256-color cube.
func GradientSGR(stops [3]RGB, t float64, colorterm string) string {
	t = max(0, min(1, t))
	a, z, u := stops[0], stops[1], t*2
	if t > 0.5 {
		a, z, u = stops[1], stops[2], (t-0.5)*2
	}
	mix := func(x, y uint8) int { return int(float64(x) + (float64(y)-float64(x))*u + 0.5) }
	c := [3]int{mix(a.R, z.R), mix(a.G, z.G), mix(a.B, z.B)}
	if colorterm == "truecolor" || colorterm == "24bit" {
		return fmt.Sprintf("\033[38;2;%d;%d;%dm", c[0], c[1], c[2])
	}
	q := func(v int) int { // the cube's levels: 0, 95, 135, 175, 215, 255
		if v < 48 {
			return 0
		}
		return min(5, (v-35)/40)
	}
	return fmt.Sprintf("\033[38;5;%dm", 16+36*q(c[0])+6*q(c[1])+q(c[2]))
}

// Name is s, a project's name, bold in the logo's gradient of the
// terminal's theme (LogoStops, Light), a color a character from magenta
// to cyan (the filter view's header); plain without color.
func Name(s string) string {
	if !color {
		return s
	}
	return nameGradient(s, LogoStops(Light()), os.Getenv("COLORTERM"))
}

func nameGradient(s string, stops [3]RGB, colorterm string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	var b strings.Builder
	for i, ch := range r {
		t := 0.0
		if len(r) > 1 {
			t = float64(i) / float64(len(r)-1)
		}
		b.WriteString(bold + GradientSGR(stops, t, colorterm) + string(ch))
	}
	return b.String() + reset
}
