package plan

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// Setup records a timed switch with guest's keys; none without one.
func TestInfoSetupTimed(t *testing.T) {
	has := func(m Machine, kv string) bool {
		for _, l := range infoSetup(m) {
			if strings.Contains(l, "'"+kv+"'") {
				return true
			}
		}
		return false
	}
	m := Machine{Network: "internet", NetworkUntil: 1764855120, NetworkAfter: "filtered"}
	if !has(m, guest.InfoNetworkUntil+"=1764855120") || !has(m, guest.InfoNetworkAfter+"=filtered") {
		t.Errorf("timed: %q", infoSetup(m))
	}
	if m := (Machine{Network: "internet"}); slices.ContainsFunc(infoSetup(m), func(l string) bool { return strings.Contains(l, "network_") }) {
		t.Errorf("not timed: %q", infoSetup(m))
	}
}

// A timed switch (network_until, network_after): before its end
// " (internet until HH:MM)" after user@machine in internet's color (the
// end in local time); after it, by the clock, the
// prompt of the mode after, as without a switch. root's: the same text
// in the mode's color after the red root@machine.
func TestPromptTimed(t *testing.T) {
	t.Parallel()
	me := whoami(t)
	until := time.Now().Add(time.Hour)
	hm := until.Local().Format("15:04")
	rec := func(u time.Time) []byte {
		return []byte("name=m\nnetwork=internet\nnetwork_until=" + strconv.FormatInt(u.Unix(), 10) + "\nnetwork_after=filtered\n")
	}
	got := promptBash(t, rec(until), `printf '%s' "${PS1@P}"`, false)
	want := "\x01\x1b[01;38;5;114m\x02" + me + "@m (internet until " + hm + ")\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
	if got != want {
		t.Errorf("before the end: got %q, want %q", got, want)
	}
	got = promptBash(t, rec(time.Now().Add(-time.Second)), `printf '%s' "${PS1@P}"`, false)
	want = "\x01\x1b[01;38;5;221m\x02" + me + "@m\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "
	if got != want {
		t.Errorf("after the end: got %q, want %q", got, want)
	}
	// The end comes while the shell runs: the next prompt is filtered's.
	// The shell writes the record itself, the end over a second ahead of
	// its own clock (builtins only): a slow start cannot pass the end
	// before its first prompt.
	got = promptBash(t, rec(until), `printf -v e '%(%s)T' -1; e=$((e + 2)); `+
		`printf 'name=m\nnetwork=internet\nnetwork_until=%s\nnetwork_after=filtered\n' "$e" > machine; `+
		`for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done; a=${PS1@P}; `+
		`while printf -v n '%(%s)T' -1; ((n < e)); do sleep 0.1; done; `+
		`for c in "${PROMPT_COMMAND[@]}"; do eval "$c"; done; b=${PS1@P}; `+
		`[[ $a == *'(internet until'* && $b != *until* && $b == *'[01;38;5;221m'* ]] && echo ended`, false)
	if got != "ended\n" {
		t.Errorf("the end while the shell runs: %q", got)
	}
	got = promptBash(t, rec(until), `printf '%s' "${PS1@P}"`, true)
	if want := "\x01\x1b[01;31m\x02root@m\x01\x1b[0m\x02\x01\x1b[01;38;5;114m\x02 (internet until " + hm + ")\x01\x1b[0m\x02:~# "; got != want {
		t.Errorf("root's: got %q, want %q", got, want)
	}
	// Garbage in the record: no timed text, the mode as recorded.
	got = promptBash(t, []byte("name=m\nnetwork=internet\nnetwork_until=$(id)\nnetwork_after=filtered\n"), `printf '%s' "${PS1@P}"`, false)
	if want := "\x01\x1b[01;38;5;114m\x02" + me + "@m\x01\x1b[0m\x02:\x01\x1b[01;34m\x02~\x01\x1b[0m\x02$ "; got != want {
		t.Errorf("garbage: got %q", got)
	}
}
