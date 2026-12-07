package ui

import (
	"strings"
	"testing"
)

// useTheme sets the config's theme for a test and resolves it anew.
func useTheme(t *testing.T, setting string) {
	t.Helper()
	old := themeSetting
	t.Cleanup(func() { SetTheme(old) })
	SetTheme(setting)
}

// The palette: dark's pastels, light's darker ones; closed grey in both.
func TestModeColors(t *testing.T) {
	for _, c := range []struct {
		mode        string
		dark, light string
	}{
		{"all", "01;38;5;176", "01;38;5;133"},
		{"internet", "01;38;5;114", "01;38;5;71"},
		{"filtered", "01;38;5;221", "01;38;5;172"},
		{"closed", "01;38;5;245", "01;38;5;245"},
		{"bogus", "", ""},
	} {
		if got := ModeSGR(c.mode, false); got != c.dark {
			t.Errorf("%s dark: %q, want %q", c.mode, got, c.dark)
		}
		if got := ModeSGR(c.mode, true); got != c.light {
			t.Errorf("%s light: %q, want %q", c.mode, got, c.light)
		}
	}
	useTheme(t, ThemeLight)
	if got := Mode("internet", true); got != "\x1b[01;38;5;71minternet\x1b[0m" {
		t.Errorf("Mode with theme light: %q", got)
	}
}

// The config decides when it says dark or light; auto takes
// VMCHAMP_THEME, then COLORFGBG, then asks the terminal; nothing known
// is dark, not known.
func TestPickTheme(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	asked := false
	answer := func(light, ok bool) func() (bool, bool) {
		return func() (bool, bool) { asked = true; return light, ok }
	}
	for _, c := range []struct {
		name         string
		setting      string
		env          map[string]string
		ask          func() (bool, bool)
		light, known bool
		asks         bool
	}{
		{"dark", ThemeDark, map[string]string{ThemeEnv: "light", "COLORFGBG": "0;15"}, answer(true, true), false, true, false},
		{"light", ThemeLight, map[string]string{ThemeEnv: "dark"}, answer(false, true), true, true, false},
		{"auto, env light", ThemeAuto, map[string]string{ThemeEnv: "light", "COLORFGBG": "15;0"}, answer(false, true), true, true, false},
		{"auto, env dark", ThemeAuto, map[string]string{ThemeEnv: "dark"}, answer(true, true), false, true, false},
		{"auto, env bogus, COLORFGBG light", ThemeAuto, map[string]string{ThemeEnv: "pink", "COLORFGBG": "0;15"}, answer(false, true), true, true, false},
		{"auto, COLORFGBG dark", ThemeAuto, map[string]string{"COLORFGBG": "15;default;0"}, answer(true, true), false, true, false},
		{"auto, asks: light", ThemeAuto, nil, answer(true, true), true, true, true},
		{"auto, asks: dark", ThemeAuto, nil, answer(false, true), false, true, true},
		{"auto, no answer", ThemeAuto, map[string]string{"COLORFGBG": "default;default"}, answer(false, false), false, false, true},
	} {
		asked = false
		light, known := pickTheme(c.setting, env(c.env), c.ask)
		if light != c.light || known != c.known || asked != c.asks {
			t.Errorf("%s: light %v known %v asked %v, want %v %v %v", c.name, light, known, asked, c.light, c.known, c.asks)
		}
	}
}

// Theme says what it found, "" when nothing told.
func TestTheme(t *testing.T) {
	useTheme(t, ThemeLight)
	if Theme() != ThemeLight || !Light() {
		t.Errorf("light: %q %v", Theme(), Light())
	}
	useTheme(t, ThemeDark)
	if Theme() != ThemeDark || Light() {
		t.Errorf("dark: %q %v", Theme(), Light())
	}
	// go test's stdout is no terminal: auto cannot ask.
	t.Setenv(ThemeEnv, "")
	t.Setenv("COLORFGBG", "")
	useTheme(t, ThemeAuto)
	if Theme() != "" || Light() {
		t.Errorf("auto without a terminal: %q %v", Theme(), Light())
	}
}

// COLORFGBG: the last field is the background; 7 and 15 are light.
func TestColorFGBG(t *testing.T) {
	for v, want := range map[string][2]bool{
		"0;15":         {true, true},
		"0;7":          {true, true},
		"0;default;15": {true, true},
		"15;0":         {false, true},
		"7;8":          {false, true},
		"15;default;0": {false, true},
		"":             {false, false},
		"15":           {false, false},
		"0;default":    {false, false},
		"0;16":         {false, false},
		"0;-1":         {false, false},
	} {
		if l, ok := colorFGBG(v); l != want[0] || ok != want[1] {
			t.Errorf("%q: %v %v, want %v", v, l, ok, want)
		}
	}
}

// The OSC 11 answer: BEL or ST, 1 to 4 hex digits a channel, the DA1
// answer around it; garbage tells nothing.
func TestParseOSC11(t *testing.T) {
	for _, c := range []struct {
		in      string
		r, g, b float64
		ok      bool
	}{
		{"\x1b]11;rgb:ffff/ffff/ffff\a\x1b[?62;22c", 1, 1, 1, true},
		{"\x1b]11;rgb:0000/0000/0000\x1b\\\x1b[?1;2c", 0, 0, 0, true},
		{"\x1b]11;rgb:ff/80/00\a", 1, 128.0 / 255, 0, true},
		{"\x1b]11;rgb:f/0/0\x1b\\", 1, 0, 0, true},
		{"\x1b]11;rgb:fff/000/fff\a", 1, 0, 1, true},
		{"xx\x1b]11;rgb:8080/8080/8080\a", 0x8080 / 65535.0, 0x8080 / 65535.0, 0x8080 / 65535.0, true},
		{"\x1b[?62;22c", 0, 0, 0, false},
		{"", 0, 0, 0, false},
		{"\x1b]11;rgb:ffff/ffff/ffff", 0, 0, 0, false},
		{"\x1b]11;rgb:ffff/ffff\a", 0, 0, 0, false},
		{"\x1b]11;rgb:fffff/0/0\a", 0, 0, 0, false},
		{"\x1b]11;rgb:gg/00/00\a", 0, 0, 0, false},
		{"\x1b]11;rgb://\a", 0, 0, 0, false},
		{"\x1b]11;rgba:ffff/ffff/ffff/ffff\a", 0, 0, 0, false},
	} {
		r, g, b, ok := parseOSC11([]byte(c.in))
		if ok != c.ok || !near(r, c.r) || !near(g, c.g) || !near(b, c.b) {
			t.Errorf("%q: %v %v %v %v, want %v %v %v %v", c.in, r, g, b, ok, c.r, c.g, c.b, c.ok)
		}
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

// Light above half the luminance: white, Solarized Light, light grey;
// dark below: black, Solarized Dark, a mid grey just under, pure green
// is light (luminance weighs green most), pure blue dark.
func TestBgLight(t *testing.T) {
	for in, want := range map[string]bool{
		"\x1b]11;rgb:ffff/ffff/ffff\a": true,
		"\x1b]11;rgb:fdfd/f6f6/e3e3\a": true,  // Solarized Light
		"\x1b]11;rgb:c0c0/c0c0/c0c0\a": true,  // light grey
		"\x1b]11;rgb:8181/8181/8181\a": true,  // just above half
		"\x1b]11;rgb:7e7e/7e7e/7e7e\a": false, // just below
		"\x1b]11;rgb:0000/2b2b/3636\a": false, // Solarized Dark
		"\x1b]11;rgb:0000/0000/0000\a": false,
		"\x1b]11;rgb:0000/ffff/0000\a": true,
		"\x1b]11;rgb:0000/0000/ffff\a": false,
	} {
		l, ok := bgLight([]byte(in))
		if !ok || l != want {
			t.Errorf("%q: light %v ok %v, want %v", in, l, ok, want)
		}
	}
	if _, ok := bgLight([]byte("\x1b[?62c")); ok {
		t.Error("no OSC 11 answer: known")
	}
	if l := luminance(0.5, 0.5, 0.5); !near(l, 0.5) {
		t.Errorf("luminance of mid grey %v", l)
	}
}

// The DA1 answer ends the wait: complete only with its final c.
func TestDA1Done(t *testing.T) {
	for in, want := range map[string]bool{
		"\x1b[?62;22c":                           true,
		"\x1b]11;rgb:cccc/cccc/cccc\a\x1b[?1;2c": true,
		"\x1b]11;rgb:cccc/cccc/cccc\a":           false,
		"\x1b[?62;22":                            false,
		"\x1b[?62x":                              false,
		"":                                       false,
	} {
		if got := da1Done([]byte(in)); got != want {
			t.Errorf("%q: %v", strings.ReplaceAll(in, "\x1b", "ESC"), got)
		}
	}
}
