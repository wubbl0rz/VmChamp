package ui

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// FuzzSafe: what a machine printed reaches the host's terminal through
// Safe, Plain and Clean with no escape sequence but a color's (Safe),
// none at all (Plain, Clean), and no control character but newline and
// tab (Safe), tab (Plain) or none (Clean): nothing sets the title,
// the clipboard (OSC 52) or the screen.
func FuzzSafe(f *testing.F) {
	for _, s := range []string{
		"\x1b[31mred\x1b[0m", "\x1b]52;c;ZXZpbA==\x07", "\x1b]0;title\x1b\\", "\x1bP+q\x1b\\", "\u009b2J", "a\rb\x08c",
		"\x1b\x1b[31m", "\x1b[\x1b]0;x\x07m", "\x1b[38;5;1m\x1b[?1049h", "\xc2\x9b31m", "\xff\x1b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		safe := Safe(s)
		rest := sgrAll.ReplaceAllString(safe, "")
		for _, r := range rest {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				t.Fatalf("Safe(%q) = %q: %U", s, safe, r)
			}
		}
		for _, c := range []struct {
			name, out, keep string
		}{{"Plain", Plain(s), "\t"}, {"Clean", Clean(s), ""}} {
			for _, r := range c.out {
				if unicode.IsControl(r) && !strings.ContainsRune(c.keep, r) {
					t.Fatalf("%s(%q) = %q: %U", c.name, s, c.out, r)
				}
			}
		}
	})
}

// sgrAll matches the color sequences Safe keeps.
var sgrAll = regexp.MustCompile(`\x1b\[[0-9;]*m`)
