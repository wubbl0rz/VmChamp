package main

import (
	"bytes"
	"testing"
)

// filter blocked add --follow, meant as filter add: a hint with the
// command to run instead; a plain text, none.
func TestBlockedTextHint(t *testing.T) {
	for _, sub := range []string{"add", "rm", "test", "groups"} {
		var b bytes.Buffer
		blockedTextHint(&b, sub)
		want := `hint: showing blocks matching "` + sub + `"; meant the subcommand?` + "\n  vmchamp filter " + sub + "\n"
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
