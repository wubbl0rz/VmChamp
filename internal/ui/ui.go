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

// SetColor sets whether the output is in color, old what it was: for
// tests of other packages that check the colors.
func SetColor(on bool) (old bool) {
	old, color = color, on
	return old
}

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

// SGR is s in the SGR parameters sgr ("36", "38;5;75"), plain without
// color.
func SGR(sgr, s string) string { return paint("\033["+sgr+"m", s) }

func Bold(s string) string { return paint(bold, s) }
func Dim(s string) string  { return paint(dim, s) }
func Cyan(s string) string { return paint(cyan, s) }

// Key is a key to press, or the form's cursor (›): bold cyan.
func Key(s string) string { return paint(bold+cyan, s) }

// Sub is a line of what a step does along the way, plain: on a terminal
// it usually goes to a Task's detail (Task.Log), elsewhere to a log.
func Sub(w io.Writer, f string, a ...any) {
	fmt.Fprintln(w, fmt.Sprintf(f, a...))
}

// Dur formats d: 850ms, 3.4s, 1m12s; whole minutes and hours as 2m and
// 1h, not Go's 2m0s and 1h0m0s.
func Dur(d time.Duration) string {
	unit := time.Second
	switch {
	case d < time.Second:
		unit = time.Millisecond
	case d < time.Minute:
		unit = 100 * time.Millisecond
	}
	s := d.Round(unit).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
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

// Rate formats a download rate in bytes per second, in the decimal units
// apt counts in: 512 B/s, 80 KB/s, 2.7 MB/s.
func Rate(bps float64) string {
	switch {
	case bps < 1000:
		return fmt.Sprintf("%.0f B/s", max(bps, 0))
	case bps < 1000*1000:
		return fmt.Sprintf("%.0f KB/s", bps/1000)
	}
	return fmt.Sprintf("%.1f MB/s", bps/1000/1000)
}

// Cup is vmchamp's cup logo, a line each: the banner's and the machine's
// greeting's (fastfetch).
var Cup = []string{"┌─────┐", "╰╮ 1 ╭╯", " ╰─┬─╯", "  ═╧═"}

// Logo prints the vmchamp banner for the help overview, only in color:
// the cup and the name in the logo's gradient (LogoStops).
func Logo(w io.Writer) {
	if !color {
		return
	}
	fmt.Fprint(w, logo(os.Getenv("COLORTERM")))
}

// logoSGR is the foreground color at t (0 … 1) of the banner's gradient:
// the logo's colors (LogoStops), the darker ones on a light terminal.
func logoSGR(t float64, colorterm string) string {
	return GradientSGR(LogoStops(Light()), t, colorterm)
}

func logo(colorterm string) string {
	cup := make([]string, len(Cup))
	for i, l := range Cup {
		pad := strings.Repeat(" ", 9-len([]rune(l)))
		cup[i] = " " + logoSGR(float64(i)/float64(len(Cup)-1), colorterm) + l + reset + pad
	}
	text := []string{
		"┬  ┬┌┬┐┌─┐┬ ┬┌─┐┌┬┐┌─┐",
		"└┐┌┘││││  ├─┤├─┤│││├─┘",
		" └┘ ┴ ┴└─┘┴ ┴┴ ┴┴ ┴┴  ",
	}
	// The name beside the cup's lower three lines, flush with its foot
	// (the cup has a line more: the rim stands alone on top).
	var b strings.Builder
	b.WriteString("\n" + strings.TrimRight(cup[0], " ") + "\n")
	for row, t := range text {
		b.WriteString(cup[row+1])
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
	b.WriteString("\n")
	return b.String()
}
