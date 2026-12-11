package ui

import (
	"fmt"
)

// RGB is a 24-bit color.
type RGB struct{ R, G, B uint8 }

// LogoStops are vmchamp's gradient, orange → gold, taken from the README
// logo; on a light terminal darker stops so it reads on white (contrast
// 5.2, 4.1, 4.6).
func LogoStops(light bool) [3]RGB {
	if light {
		return [3]RGB{{0xc2, 0x41, 0x0c}, {0xcf, 0x5a, 0x06}, {0xad, 0x63, 0x00}}
	}
	return [3]RGB{{0xf0, 0x96, 0x48}, {0xe8, 0xa8, 0x44}, {0xfc, 0xd2, 0x3c}}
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
		switch {
		case v < 48: // nearer 0 than 95
			return 0
		case v < 115: // nearer 95 than 135
			return 1
		}
		return min(5, (v-35)/40)
	}
	return fmt.Sprintf("\033[38;5;%dm", 16+36*q(c[0])+6*q(c[1])+q(c[2]))
}
