package main

import (
	"bytes"
	"strings"
	"testing"
)

// --since quotes the user's own text back, not Go's form of it.
func TestBlockedSinceOwnText(t *testing.T) {
	if _, errOut, code := runMain(t, "filter", "blocked", "--since", "-1h"); code == 0 || !strings.Contains(errOut, "--since -1h: must be positive, as 1h") {
		t.Errorf("exit %d:\n%s", code, errOut)
	}
	if _, errOut, _ := runMain(t, "filter", "blocked", "--since", "soon"); !strings.Contains(errOut, `invalid value "soon" for option --since`) {
		t.Errorf("a bad duration:\n%s", errOut)
	}
}

// "filter blocked add --follow" meant as filter add gets a hint with the
// right command; plain text gets none.
func TestBlockedTextHint(t *testing.T) {
	for _, sub := range []string{"add", "rm", "test", "groups"} {
		var b bytes.Buffer
		blockedTextHint(&b, sub)
		want := `hint: showing blocks matching "` + sub + `"; did you mean` + "\n  vmchamp filter " + sub + "\n"
		if got := b.String(); got != want {
			t.Errorf("%s: %q, want %q", sub, got, want)
		}
	}
	for _, text := range []string{"", "github", "blocked", "adding", "edit"} {
		var b bytes.Buffer
		blockedTextHint(&b, text)
		if b.Len() != 0 {
			t.Errorf("%q: %q", text, b.String())
		}
	}
}
