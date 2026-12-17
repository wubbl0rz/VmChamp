package ui

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The values of vmchamp's config key theme: which colors the network
// modes have (ModeSGR), the dark terminal's or the light one's.
const (
	ThemeAuto  = "auto" // asks the terminal (Light)
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// ThemeEnv carries the resolved theme into a machine (ssh SendEnv, kept
// in plan.ThemeFile), where the prompt never asks the terminal. On the
// host, with theme auto, Light trusts it before asking the terminal.
const ThemeEnv = "VMCHAMP_THEME"

var (
	themeSetting = ThemeAuto
	themeOnce    sync.Once
	themeLight   bool
	themeKnown   bool
)

// SetTheme sets the theme of the config (ThemeAuto, ThemeDark,
// ThemeLight); the next Light resolves it anew. Not concurrent with
// Light: at the start of a command.
func SetTheme(t string) { themeSetting, themeOnce = t, sync.Once{} }

// ThemeSetting is what SetTheme set, ThemeAuto by default.
func ThemeSetting() string { return themeSetting }

// Light tells whether the network modes take the light terminal's
// colors. Resolved once, on first use (pickTheme): theme auto may query
// the terminal, so call it only when a mode is colored.
func Light() bool {
	resolveTheme()
	return themeLight
}

// Theme is the resolved theme, ThemeDark or ThemeLight; "" when theme
// auto could not tell (no terminal to ask, NO_COLOR, no answer).
func Theme() string {
	resolveTheme()
	switch {
	case !themeKnown:
		return ""
	case themeLight:
		return ThemeLight
	}
	return ThemeDark
}

func resolveTheme() {
	themeOnce.Do(func() { themeLight, themeKnown = pickTheme(themeSetting, os.Getenv, askTerminal) })
}

// pickTheme decides light or dark: the setting if it says; with auto
// ThemeEnv, then COLORFGBG, then ask (the terminal's background).
// known is false when nothing told: dark then.
func pickTheme(setting string, getenv func(string) string, ask func() (light, ok bool)) (light, known bool) {
	switch setting {
	case ThemeDark:
		return false, true
	case ThemeLight:
		return true, true
	}
	switch getenv(ThemeEnv) {
	case ThemeDark:
		return false, true
	case ThemeLight:
		return true, true
	}
	if l, ok := colorFGBG(getenv("COLORFGBG")); ok {
		return l, true
	}
	return ask()
}

// colorFGBG reads COLORFGBG ("fg;bg" or "fg;default;bg", as rxvt and
// Konsole set it): background 7 or 15 is light, another color number
// dark; anything else does not tell.
func colorFGBG(v string) (light, ok bool) {
	if v == "" {
		return false, false
	}
	f := strings.Split(v, ";")
	n, err := strconv.Atoi(f[len(f)-1])
	if err != nil || n < 0 || n > 15 || len(f) < 2 {
		return false, false
	}
	return n == 7 || n == 15, true
}

// bgQuery asks the terminal its background color (OSC 11), then its
// device attributes (DA1), which every terminal answers: the second
// answer ends the wait at once where the first never comes.
const bgQuery = "\033]11;?\a\033[c"

// bgTimeout is how long askTerminal waits for the answers.
const bgTimeout = 100 * time.Millisecond

// askTerminal asks the terminal whether its background is light, only
// where colors are wanted (no NO_COLOR, TERM not dumb) and stdin and
// stdout are the terminal. A terminal without an answer leaves it to
// the desktop's appearance where there is one (systemLight: macOS).
func askTerminal() (light, ok bool) {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false, false
	}
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !isTerminal(in) || !isTerminal(out) {
		return false, false
	}
	if l, ok := bgLight(queryTerminal(in, out, bgTimeout)); ok {
		return l, true
	}
	return systemLight()
}

// bgLight reads the terminal's answer to bgQuery: whether the
// background is light (luminance), ok false without an OSC 11 answer.
func bgLight(answer []byte) (light, ok bool) {
	r, g, b, ok := parseOSC11(answer)
	if !ok {
		return false, false
	}
	return luminance(r, g, b) > 0.5, true
}

// parseOSC11 finds the answer to OSC 11 in b, "\e]11;rgb:R/G/B" ended
// by BEL or ST (\e\\), each channel 1 to 4 hex digits; the channels
// scaled to 0 … 1.
func parseOSC11(b []byte) (r, g, bl float64, ok bool) {
	i := bytes.Index(b, []byte("\033]11;rgb:"))
	if i < 0 {
		return 0, 0, 0, false
	}
	rest := b[i+len("\033]11;rgb:"):]
	end := bytes.IndexByte(rest, '\a')
	if st := bytes.Index(rest, []byte("\033\\")); st >= 0 && (end < 0 || st < end) {
		end = st
	}
	if end < 0 {
		return 0, 0, 0, false
	}
	parts := strings.Split(string(rest[:end]), "/")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	var c [3]float64
	for k, p := range parts {
		if len(p) < 1 || len(p) > 4 {
			return 0, 0, 0, false
		}
		v, err := strconv.ParseUint(p, 16, 16)
		if err != nil {
			return 0, 0, 0, false
		}
		c[k] = float64(v) / float64(uint64(1)<<(4*len(p))-1)
	}
	return c[0], c[1], c[2], true
}

// luminance is the color's (sRGB channels 0 … 1) luminance as Rec. 709
// weighs the channels, 0 black … 1 white.
func luminance(r, g, b float64) float64 { return 0.2126*r + 0.7152*g + 0.0722*b }

// da1Done tells whether b holds the end of a DA1 answer, "\e[?…c".
func da1Done(b []byte) bool {
	i := bytes.LastIndex(b, []byte("\033[?"))
	if i < 0 {
		return false
	}
	for _, c := range b[i+3:] {
		switch {
		case c == 'c':
			return true
		case c >= '0' && c <= '9' || c == ';':
		default:
			return false
		}
	}
	return false
}
