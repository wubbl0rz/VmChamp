package plan

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// Setup records a switch until stop with guest's key; none without one.
func TestInfoSetupUntilStop(t *testing.T) {
	has := func(m Machine, kv string) bool {
		for _, l := range infoSetup(m) {
			if strings.Contains(l, "'"+kv+"'") {
				return true
			}
		}
		return false
	}
	m := Machine{Network: "internet", NetworkAfter: "filtered"}
	if !has(m, guest.InfoNetworkAfter+"=filtered") {
		t.Errorf("until stop: %q", infoSetup(m))
	}
	if m := (Machine{Network: "internet"}); slices.ContainsFunc(infoSetup(m), func(l string) bool { return strings.Contains(l, "network_") }) {
		t.Errorf("without: %q", infoSetup(m))
	}
}

// A switch until stop shows " (internet until stop)" in the mode's
// color; root's likewise; a bad mode shows nothing of it.
func TestPromptUntilStop(t *testing.T) {
	guestScript(t)
	t.Parallel()
	me := whoami(t)
	rec := []byte("name=m\nnetwork=internet\nnetwork_after=filtered\n")
	got := promptBash(t, rec, `printf '%s' "${PS1@P}"`, false)
	want := "\x01\x1b[01;38;5;114m\x02" + me + "@m (internet until stop)\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	got = promptBash(t, rec, `printf '%s' "${PS1@P}"`, true)
	if want := "\x01\x1b[01;31m\x02root@m\x01\x1b[0m\x02\x01\x1b[01;38;5;114m\x02 (internet until stop)\x01\x1b[0m\x02:~# "; got != want {
		t.Errorf("root's: got %q, want %q", got, want)
	}
	// The same mode after: no switch.
	got = promptBash(t, []byte("name=m\nnetwork=internet\nnetwork_after=internet\n"), `printf '%s' "${PS1@P}"`, false)
	if want := "\x01\x1b[01;38;5;114m\x02" + me + "@m\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "; got != want {
		t.Errorf("same: got %q", got)
	}
	// Garbage as the mode: no color, no text.
	got = promptBash(t, []byte("name=m\nnetwork=$(id)\nnetwork_after=filtered\n"), `printf '%s' "${PS1@P}"`, false)
	if strings.Contains(got, "until") || strings.Contains(got, "uid=") {
		t.Errorf("garbage: got %q", got)
	}
}
