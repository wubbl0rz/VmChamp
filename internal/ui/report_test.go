package ui

import (
	"errors"
	"fmt"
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

// A machine's words in an error (Untrusted, also wrapped) never become
// vmchamp's fix line (audit2 MSC-3).
func TestErrorUntrustedNoFix(t *testing.T) {
	machine := Untrusted(errors.New("in web: x: sudo id"))
	for _, err := range []error{machine, fmt.Errorf("clone: %w", machine)} {
		var b strings.Builder
		Error(&b, err)
		if want := "error: " + err.Error() + "\n"; b.String() != want {
			t.Errorf("got %q, want %q", b.String(), want)
		}
	}
	if Untrusted(nil) != nil || IsUntrusted(errors.New("x")) {
		t.Error("Untrusted(nil) or IsUntrusted of a plain error")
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

// On a narrow terminal a long middle column is cut, so the last keeps
// room: a feature's long requires left its summary only "…".
func TestTableSqueeze(t *testing.T) {
	defer func(c bool, tw func() int) { color, termWidth = c, tw }(color, termWidth)
	color, termWidth = true, func() int { return 50 }
	var b strings.Builder
	Table(&b, []string{"name", "requires", "summary"}, [][]string{
		{"podman", "not container on alma8; not with docker on alma8", "rootless Podman for the user"},
		{"build", "any", "C/C++ build tools"},
	})
	lines := strings.Split(strings.TrimSuffix(escape.ReplaceAllString(b.String(), ""), "\n"), "\n")
	for _, l := range lines {
		if n := Visible(l); n > 50 {
			t.Errorf("line of %d: %q", n, l)
		}
	}
	if !strings.Contains(lines[1], "not container…  rootless Podman") || !strings.Contains(lines[2], "C/C++ build tools") {
		t.Errorf("got\n%s", strings.Join(lines, "\n"))
	}
	// Wide enough: nothing cut.
	termWidth = func() int { return 200 }
	b.Reset()
	Table(&b, []string{"name", "requires", "summary"}, [][]string{{"podman", "not container on alma8; not with docker on alma8", "rootless"}})
	if !strings.Contains(escape.ReplaceAllString(b.String(), ""), "on alma8  rootless") {
		t.Errorf("got\n%s", b.String())
	}
}

// On a terminal a long KV value, problem or header goes on indented,
// broken at a space (a header before a " · "), not mid-word at the edge
// under the keys and tags; piped, nothing is broken.
func TestWrapOnTerminal(t *testing.T) {
	defer func(c bool, tw func() int) { color, termWidth = c, tw }(color, termWidth)
	color, termWidth = true, func() int { return 40 }
	plain := func(s string) string { return escape.ReplaceAllString(s, "") }
	var b strings.Builder
	KV(&b, "theme", "auto%s", Aside("default · the colors of the network modes"))
	if got, want := plain(b.String()), "    theme       auto · default · the\n                colors of the network\n                modes\n"; got != want {
		t.Errorf("KV:\n%s\nwant\n%s", got, want)
	}
	b.Reset()
	Problem(&b, KindWarning, "nixpod: project directory gone · /var/tmp/nix", "vmchamp move --relink · in its new directory takes it over")
	for _, l := range strings.Split(strings.TrimSuffix(plain(b.String()), "\n"), "\n") {
		if len([]rune(l)) > 39 {
			t.Errorf("line of %d: %q", len([]rune(l)), l)
		}
	}
	if got := plain(b.String()); !strings.Contains(got, "\n  vmchamp move --relink · in its new\n    directory") {
		t.Errorf("problem:\n%s", got)
	}
	if got, want := plain(Wrap("vmchamp  1.0  all fine"+Aside("docker 29 · kvm · 3 machines, 2 running"), 2)), "vmchamp  1.0  all fine · docker 29\n  · kvm · 3 machines, 2 running"; got != want {
		t.Errorf("Wrap:\n%s\nwant\n%s", got, want)
	}
	// A value of several lines goes on under the value, piped too.
	termWidth = func() int { return 80 }
	for _, c := range []bool{true, false} {
		color = c
		b.Reset()
		KV(&b, "devices", "ANT Stick · attached\nLedger Nano · not attached")
		if got, want := plain(b.String()), "    devices     ANT Stick · attached\n                Ledger Nano · not attached\n"; got != want {
			t.Errorf("color %v:\n%s\nwant\n%s", c, got, want)
		}
	}
	color = false
	b.Reset()
	KV(&b, "theme", "auto · default · the colors of the network modes, long enough")
	if strings.Count(b.String(), "\n") != 1 {
		t.Errorf("piped KV broken:\n%s", b.String())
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
