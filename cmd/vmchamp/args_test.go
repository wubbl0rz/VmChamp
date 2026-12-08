package main

import (
	"slices"
	"strings"
	"testing"
)

// Options go before, between and after the positionals; -- ends them;
// an option's value is never a positional, even one that looks like it.
func TestParseInterspersed(t *testing.T) {
	for _, c := range []struct {
		args []string
		pos  []string
		b    bool
		s    string
	}{
		{[]string{"--b", "--s", "v", "x", "y"}, []string{"x", "y"}, true, "v"},
		{[]string{"x", "--b", "y", "--s=v"}, []string{"x", "y"}, true, "v"},
		{[]string{"x", "y", "--s", "v"}, []string{"x", "y"}, false, "v"},
		{[]string{"x", "--", "--b", "y"}, []string{"x", "--b", "y"}, false, ""},
		{[]string{"--", "-s", "v"}, []string{"-s", "v"}, false, ""},
		{[]string{"x", "--s", "y", "z"}, []string{"x", "z"}, false, "y"},
		{[]string{"--s", "--", "x", "--b"}, []string{"x", "--b"}, false, "--"},
		{nil, nil, false, ""},
	} {
		fl := newFlags("x")
		b, s := fl.Bool("b", false, ""), fl.String("s", "", "")
		pos := parseInterspersed(fl, c.args)
		if !slices.Equal(pos, c.pos) || *b != c.b || *s != c.s {
			t.Errorf("%q: pos %q b %v s %q; want %q %v %q", c.args, pos, *b, *s, c.pos, c.b, c.s)
		}
	}
}

// An unknown option, before or after a positional, is the command's
// error in words, exit 2; after -- it is a positional.
func TestParseInterspersedUnknown(t *testing.T) {
	for _, args := range [][]string{
		{"network", "--bogus"},
		{"network", "internet", "--bogus"},
		{"features", "test", "x", "--bogus"},
		// Every command: logs app --follow, as completion offers it.
		{"logs", "x", "--bogus"},
		{"status", "x", "--bogus"},
		{"start", "x", "--bogus"},
		{"stop", "x", "--bogus"},
		{"setup", "x", "--bogus"},
		{"pull", "x", "--bogus"},
		{"scratch", "x", "--bogus"},
		{"rm", "x", "y", "--bogus"},
	} {
		_, stderr, code := runMain(t, args...)
		if code != 2 || !strings.Contains(stderr, "unknown option --bogus") || !strings.Contains(stderr, "vmchamp "+args[0]+" --help") {
			t.Errorf("%q: exit %d, %q", args, code, stderr)
		}
	}
	_, stderr, code := runMain(t, "features", "test", "--", "--bogus", "x")
	if code != 2 || strings.Contains(stderr, "unknown option") || !strings.Contains(stderr, "takes one name") {
		t.Errorf("features test -- --bogus x: exit %d, %q", code, stderr)
	}
}
