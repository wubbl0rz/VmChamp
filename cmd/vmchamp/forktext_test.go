package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// What the target sends (a note, an error, its fix) is printed without
// its escapes or C1 controls: the peer cannot drive the terminal.
func TestForkTargetTextClean(t *testing.T) {
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	bad := "x\x1b]52;c;aGk=\x07y\u009b2Jz"
	clean := func(what, s string) {
		t.Helper()
		if strings.ContainsAny(s, "\x1b\x07\u009b") {
			t.Errorf("%s: %q", what, s)
		}
	}
	clean("note", forkNote("me@target", bad))
	clean("error", forkError(&fork.RemoteError{Msg: bad}, nil, "me@target", "vmchamp").Error())
	clean("error with fix", forkError(&fork.RemoteError{Msg: bad, Fix: "vmchamp rm " + bad}, nil, "me@target", "vmchamp").Error())
}
