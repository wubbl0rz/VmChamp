package ui

import (
	"errors"
	"strings"
	"testing"
)

// A fatal error is git-style; a command at its end goes on the next line.
func TestErrorSplitsFix(t *testing.T) {
	for msg, want := range map[string]string{
		"proj has no settings yet: vmchamp setup":           "error: proj has no settings yet\n  vmchamp setup\n",
		"proj has no settings yet; run vmchamp setup first": "error: proj has no settings yet\n  vmchamp setup\n",
		"setup asks questions: run it in a terminal":        "error: setup asks questions: run it in a terminal\n",
		"a: vmchamp x: b":                         "error: a: vmchamp x: b\n",
		"two\nlines: vmchamp setup":               "error: two\nlines: vmchamp setup\n",
		"in colour: \x1b[36mvmchamp start\x1b[0m": "error: in colour\n  vmchamp start\n",
	} {
		var b strings.Builder
		Error(&b, errors.New(msg))
		if b.String() != want {
			t.Errorf("%q: got %q, want %q", msg, b.String(), want)
		}
	}
}

// Problems: a blank line before the first problem only; none written,
// none.
func TestProblemsBlankLine(t *testing.T) {
	var b strings.Builder
	w := Problems(&b)
	if b.Len() != 0 {
		t.Fatalf("before any problem: %q", b.String())
	}
	Warn(w, "one")
	Problem(w, KindHint, "two", "vmchamp x")
	if want := "\nwarning: one\nhint: two\n  vmchamp x\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// KV: indent 4, a key column of at least 10, two spaces; KVList as wide
// as its widest key.
func TestKV(t *testing.T) {
	var b strings.Builder
	KV(&b, "ssh", "%s", "x")
	var l KVList
	l.Add("a", "1")
	l.Add("virtiofsd_sandbox", "2")
	l.Write(&b)
	want := "    ssh         x\n    a                  1\n    virtiofsd_sandbox  2\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

// Table: head, indent 2, two spaces between columns, right-aligned ones.
func TestTable(t *testing.T) {
	var b strings.Builder
	Table(&b, []string{"name", "count", "what"}, [][]string{{"a", "3", "x"}, {"bbb", "12", "yy"}}, 1)
	want := "  name  count  what\n  a         3  x\n  bbb      12  yy\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
	if got := CutVisible("abcdef", 4); got != "abc…" {
		t.Errorf("CutVisible: %q", got)
	}
}

// SplitFix leaves no C1 control (U+009B is a CSI, as UTF-8 too) in what
// or fix, nor any other control but newline and tab.
func TestSplitFixC1(t *testing.T) {
	what, fix := SplitFix("bad\u009b31m\x07 thing: vmchamp start\u0085x")
	if what != "bad 31m  thing" || fix != "vmchamp start x" {
		t.Errorf("got %q, %q", what, fix)
	}
}
