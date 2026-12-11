package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCut(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"hello", 10, "hello"},
		{"hello", 5, "hello"},
		{"hello", 4, "hel…"},
		{"äöüß€", 3, "äö…"},
		{"hello", 1, "h"},
		{"hello", 0, ""},
		{"hello", -3, ""},
	} {
		if got := Cut(c.in, c.n); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"  plain  ":                   "plain",
		"a\tb":                        "a b",
		"\x1b[1;32mgreen\x1b[0m text": "green text",
		"bell\a":                      "bell",
		// Format characters: bidi controls, zero width, a BOM go; the
		// emoji joiner stays.
		"pre-commit\u202eelpmas.":            "pre-commitelpmas.",
		"a\u2066b\u2069c\u200e\u200f\u061cd": "abcd",
		"x\u200b\ufeffy":                     "xy",
		"\U0001f469\u200d\U0001f4bb":         "\U0001f469\u200d\U0001f4bb",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

// Console lines as Debian 13 and Fedora 43 write them on ttyS0 (agetty,
// systemd), and the escapes that are left of them else.
func TestPlainEscapes(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"debian agetty",
			"\x1b[!p\x1b]104\a\x1b[?7h\x1b[6n\x1b[32766;32766H\x1b[6n[    8.300915] watchdog: watchdog0: watchdog did not stop!\r",
			"[    8.300915] watchdog: watchdog0: watchdog did not stop!"},
		{"debian login",
			"wv-deb login: \x1b[!p\x1b]104\a\x1b[?7h\x1b[6n\x1b[32766;32766H\x1b[6n[  207.539817] watchdog: watchdog0: watchdog did not stop!\r",
			"wv-deb login: [  207.539817] watchdog: watchdog0: watchdog did not stop!"},
		{"fedora boot",
			"\x1bP+q6E616D65\x1b\\\x1b[18t\x1b7\x1b[32766;32766H\x1b[6n\x1b8\x1b[!p\x1b]104\x1b\\\x1b[0m\x1b[?7h\x1b[1G\x1b[0J\x1b]3008;start=6483842c88504c549d4aac0c351e1566;user=root;hostname=fedora;machineid=0b5b994bfed44795bbebfdacbba87b4e;bootid=edc35de259a444ba8af79a5fd69f16f5;pid=1;pidfdid=1;comm=systemd;type=boot\x1b\\\x1bP+q6E616D65\x1b\\\r",
			""},
		{"fedora reboot",
			"wv-fed login: \x1b[!p\x1b]104\x1b\\\x1b[0m\x1b[?7h\x1b[1G\x1b[0J\x1b7\x1b[32766;32766H\x1b[6n\x1b8\x1b]3008;end=d953d4b013aa4b63a77c6c83398ea6e1\x1b\\[   32.562225] reboot: Restarting system\r",
			"wv-fed login: [   32.562225] reboot: Restarting system"},
		{"save restore cursor", "a\x1b7b\x1b8c", "abc"},
		{"keypad modes", "\x1b=x\x1b>y", "xy"},
		{"reset", "\x1bcfresh", "fresh"},
		{"charsets", "\x1b(Bline\x1b)0 drawn\x1b%G", "line drawn"},
		{"index, next line", "\x1bDa\x1bEb\x1bMc", "abc"},
		{"csi private", "\x1b[>4;1m\x1b[<u\x1b[=5ux", "x"},
		{"osc bel", "\x1b]0;title\atext", "text"},
		{"osc unterminated", "text\x1b]0;title", "text"},
		{"apc pm sos", "\x1b_apc\x1b\\a\x1b^pm\x1b\\b\x1bXsos\x1b\\c", "abc"},
		{"lone esc", "a\x1b", "a"},
		{"indent kept", "  \x1b[1mbold\x1b[0m\tx", "  bold\tx"},
	} {
		if got := Plain(c.in); got != c.want {
			t.Errorf("%s: Plain(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// The clock moves on with the time alone: no Set or Detail between the
// ticks, as while a step prints nothing.
func TestSpinnerTicksWithoutOutput(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	s := newSpinner(&out, func() time.Time { return now })
	s.Since(now)
	s.Set("installing Debian")
	s.Detail("bootstrap VM: root /dev/vda, out /dev/vdb")
	last := func() string {
		draws := strings.Split(out.String(), "\r\033[K")
		return draws[len(draws)-1]
	}
	if got := last(); !strings.Contains(got, "installing Debian") || !strings.Contains(got, "0:00") {
		t.Fatalf("first line %q", got)
	}
	for _, c := range []struct {
		d    time.Duration
		want string
	}{{time.Second, "0:01"}, {30 * time.Second, "0:31"}, {25 * time.Second, "0:56"}, {70 * time.Second, "2:06"}} {
		now = now.Add(c.d)
		s.tick()
		got := last()
		if !strings.Contains(got, c.want) || !strings.Contains(got, "root /dev/vda") {
			t.Errorf("after %s more: %q, want the clock at %s and the detail", c.d, got, c.want)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("a tick wrote a new line: %q", got)
		}
	}
}

// A command's line (Output) gets how long the command has been quiet
// once it is quiet outputQuiet; a new line starts over, the same line
// again does not; Detail's line never gets it.
func TestSpinnerOutputQuiet(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	s := newSpinner(&out, func() time.Time { return now })
	s.Since(now)
	s.Set("installing the features")
	last := func() string {
		draws := strings.Split(out.String(), "\r\033[K")
		return draws[len(draws)-1]
	}
	step := func(d time.Duration, want, not string) {
		t.Helper()
		now = now.Add(d)
		s.tick()
		got := last()
		if !strings.Contains(got, want) || not != "" && strings.Contains(got, not) {
			t.Errorf("%q, want %q, not %q", got, want, not)
		}
	}
	s.Output("Unpacking mise (2026.12.2) ...")
	step(time.Second, "Unpacking mise (2026.12.2) ...", "... 1s")
	step(time.Second, "Unpacking mise (2026.12.2) ... 2s", "")
	s.Output("Unpacking mise (2026.12.2) ...")
	step(7*time.Second, "Unpacking mise (2026.12.2) ... 9s", "")
	step(60*time.Second, "Unpacking mise (2026.12.2) ... 1:09", "")
	s.Output("Setting up mise (2026.12.2) ...")
	step(time.Second, "Setting up mise (2026.12.2) ...", "... 1s")
	s.Detail("cleaning the layer up")
	step(5*time.Second, "cleaning the layer up", "up 5s")
	s.Output("Processing triggers")
	s.Set("saving the image")
	step(5*time.Second, "saving the image", "5s")
}

// Without a title (between Finish and Set) a tick draws nothing.
func TestSpinnerTickWithoutTitle(t *testing.T) {
	var out bytes.Buffer
	s := newSpinner(&out, time.Now)
	s.tick()
	if out.Len() != 0 {
		t.Errorf("drew %q", out.String())
	}
}
