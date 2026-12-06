package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// The names of vmchamp internal: the commands that had them top level
// before, and none other.
var internalNames = []string{"bridge", "ssh-stdio", "netd", "vsockd", "confine", "consoled", "tap",
	"container-boot", "container-limits", "guest", "reclaimd", "complete"}

func TestInternalCommands(t *testing.T) {
	cmds := internalCommands()
	if len(cmds) != len(internalNames) {
		t.Errorf("%d internal commands, want %d", len(cmds), len(internalNames))
	}
	for _, n := range internalNames {
		if cmds[n] == nil {
			t.Errorf("no internal %s", n)
		}
	}
}

// vmchamp internal NAME runs NAME; alone or with another name it says
// it is vmchamp's own and exits 2.
func TestInternalDispatch(t *testing.T) {
	// guest without a tool: its own usage error, under its new name.
	_, stderr, code := runMain(t, "internal", "guest")
	if code != 2 || !strings.Contains(stderr, "error: want a tool") {
		t.Errorf("internal guest: exit %d, %q", code, stderr)
	}
	// complete with an unknown command: nothing, exit 0.
	if out, stderr, code := runMain(t, "internal", "complete", "nope"); code != 0 || out != "" || stderr != "" {
		t.Errorf("internal complete nope: exit %d, %q %q", code, out, stderr)
	}
	for _, args := range [][]string{{"internal"}, {"internal", "nope"}, {"internal", "--help"}, {"internal", "apparmor-profile"}} {
		out, stderr, code := runMain(t, args...)
		if code != 2 || out != "" || stderr != "vmchamp internal: for vmchamp's own use\n" {
			t.Errorf("%q: exit %d, %q %q", args, code, out, stderr)
		}
	}
}

// The old top-level names are gone: no aliases.
func TestInternalOldNamesUnknown(t *testing.T) {
	for _, n := range append(slices.Clone(internalNames), "__complete") {
		_, stderr, code := runMain(t, n)
		if code != 2 || !strings.Contains(stderr, "unknown command "+`"`+n+`"`) {
			t.Errorf("%s: exit %d, %q", n, code, stderr)
		}
	}
}

// internal is in no help page, no completion; apparmor-profile stays
// top level, with its own page.
func TestInternalHidden(t *testing.T) {
	var b bytes.Buffer
	overview(&b)
	if strings.Contains(b.String(), "internal") {
		t.Errorf("internal in the overview:\n%s", b.String())
	}
	for _, n := range append([]string{"internal"}, internalNames...) {
		if _, ok := findDoc(n); ok {
			t.Errorf("%s has a help page", n)
		}
	}
	if _, stderr, code := runMain(t, "help", "internal"); code != 2 || !strings.Contains(stderr, `unknown command "internal"`) {
		t.Errorf("help internal: exit %d, %q", code, stderr)
	}
	for _, c := range compCommands() {
		if c.name == "internal" || slices.Contains(c.args, "internal") {
			t.Errorf("internal in completion: %+v", c)
		}
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		out, _, code := runMain(t, "completion", sh)
		if code != 0 {
			t.Fatalf("completion %s: exit %d", sh, code)
		}
		// Only the calls of vmchamp internal complete, no candidate.
		if n, m := strings.Count(out, "internal"), strings.Count(out, "internal complete"); n != m {
			t.Errorf("completion %s: internal %d times, as internal complete %d", sh, n, m)
		}
	}
	if _, ok := findDoc("apparmor-profile"); !ok {
		t.Error("apparmor-profile has no help page")
	}
}
