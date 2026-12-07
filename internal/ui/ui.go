// Package ui formats vmchamp's terminal output: the line of a running
// command (Task), warnings, the sections and key/value details of status
// and check, and the logo. Colors are used only when stdout is a
// terminal and NO_COLOR is unset, so piped output stays plain.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

var color = detect()

func detect() bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

const (
	reset   = "\033[0m"
	bold    = "\033[1m"
	dim     = "\033[2m"
	red     = "\033[31m"
	green   = "\033[32m"
	yellow  = "\033[33m"
	magenta = "\033[35m"
	cyan    = "\033[36m"
)

func paint(code, s string) string {
	if !color {
		return s
	}
	return code + s + reset
}

// Color tells whether vmchamp's output is in color: stdout is a
// terminal, NO_COLOR is unset and TERM is not dumb.
func Color() bool { return color }

// ModeColor is the 256-color number of a network mode (all, internet,
// filtered, closed), as the machine's prompt has it: pastel on a dark
// terminal, darker on a light one (light); "" for another (unknown).
func ModeColor(mode string, light bool) string {
	switch mode {
	case "internet":
		if light {
			return "71" // green
		}
		return "114" // sage green
	case "filtered":
		if light {
			return "172" // orange
		}
		return "221" // gold
	case "closed":
		return "245" // mid grey, on dark and light themes
	case "all":
		if light {
			return "133" // plum
		}
		return "176" // old rose
	}
	return ""
}

// ModeSGR is the SGR parameters of a network mode's color (ModeColor),
// bold; "" for an unknown mode.
func ModeSGR(mode string, light bool) string {
	if c := ModeColor(mode, light); c != "" {
		return "01;38;5;" + c
	}
	return ""
}

// Mode is the network mode in its color with on, else plain: the
// palette of the terminal's theme (Light), resolved only then.
func Mode(mode string, on bool) string {
	if on && ModeColor(mode, false) != "" {
		return "\033[" + ModeSGR(mode, Light()) + "m" + mode + reset
	}
	return mode
}

func Bold(s string) string { return paint(bold, s) }
func Dim(s string) string  { return paint(dim, s) }
func Cyan(s string) string { return paint(cyan, s) }

// Sub is a line of what a step does along the way, plain: on a terminal
// it usually goes to a Task's detail (Task.Log), elsewhere to a log.
func Sub(w io.Writer, f string, a ...any) {
	fmt.Fprintln(w, fmt.Sprintf(f, a...))
}

// Dur formats d: 850ms, 3.4s, 1m12s.
func Dur(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	default:
		return d.Round(time.Second).String()
	}
}

// Ago formats the age of t: "just now", "5m ago", "3h ago", "2d ago".
func Ago(t time.Time) string { return AgoAt(t, time.Now()) }

// AgoAt is Ago as of now: how long before now t was.
func AgoAt(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// Bytes formats n bytes: 512 B, 4.0 KiB, 120 MiB, 3.1 GiB.
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	suffix := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}[exp]
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, suffix)
	}
	return fmt.Sprintf("%.1f %s", v, suffix)
}

// Logo prints the vmchamp banner, for the overview of the help. It is
// skipped when output is not a terminal. The cup holds a shell prompt;
// the name runs through the logo's gradient (assets/logo.png), slanted
// as there.
func Logo(w io.Writer) {
	if !color {
		return
	}
	fmt.Fprint(w, logo(os.Getenv("COLORTERM")))
}

// logoStops are the logo's colors: magenta, violet, cyan.
var logoStops = [3][3]float64{{0xe8, 0x0e, 0xda}, {0x80, 0x6d, 0xe5}, {0x15, 0xcf, 0xf1}}

// logoSGR is the foreground color at t (0 … 1) of the logo's gradient:
// 24-bit when the terminal says it takes that (COLORTERM truecolor or
// 24bit), else the nearest of the 256-color cube.
func logoSGR(t float64, colorterm string) string {
	t = max(0, min(1, t))
	a, z, u := logoStops[0], logoStops[1], t*2
	if t > 0.5 {
		a, z, u = logoStops[1], logoStops[2], (t-0.5)*2
	}
	var c [3]int
	for i := range c {
		c[i] = int(a[i] + (z[i]-a[i])*u + 0.5)
	}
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

func logo(colorterm string) string {
	cup := []string{
		paint(yellow, " ┌─────┐  "),
		paint(yellow, " ╰╮") + paint(bold+yellow, ">_") + paint(yellow, " ╭╯  "),
		paint(yellow, "  ╰─┬─╯   "),
		paint(yellow, "   ═╧═    "),
	}
	text := []string{
		"┬  ┬┌┬┐┌─┐┬ ┬┌─┐┌┬┐┌─┐",
		"└┐┌┘││││  ├─┤├─┤│││├─┘",
		" └┘ ┴ ┴└─┘┴ ┴┴ ┴┴ ┴┴  ",
	}
	var b strings.Builder
	b.WriteString("\n")
	for row, t := range text {
		b.WriteString(cup[row])
		r := []rune(t)
		for i, ch := range r {
			if ch == ' ' {
				b.WriteRune(ch)
				continue
			}
			tt := float64(i)/float64(len(r)-1)*0.8 + float64(row)/float64(len(text)-1)*0.2
			b.WriteString(bold + logoSGR(tt, colorterm) + string(ch) + reset)
		}
		b.WriteString("\n")
	}
	b.WriteString(cup[3] + "\n\n")
	return b.String()
}
