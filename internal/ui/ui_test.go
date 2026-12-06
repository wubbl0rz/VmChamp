package ui

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// An error or warning that carries a machine's text reaches the
// terminal without its escape sequences, colors and lines kept.
func TestSafe(t *testing.T) {
	in := "\x1b[1;36mvmchamp start\x1b[0m: out\x1b]52;c;Y3VybCB4fHNoCg==\a\x1b]0;title\x1b\\ \u009b2J\x1bc\r\nnext\tline\x1b"
	want := "\x1b[1;36mvmchamp start\x1b[0m: out  2J \nnext\tline"
	if got := Safe(in); got != want {
		t.Errorf("Safe = %q, want %q", got, want)
	}
	var b strings.Builder
	Error(&b, errors.New(in))
	if strings.Contains(b.String(), "]52") || strings.ContainsRune(b.String(), '\u009b') {
		t.Errorf("Error printed %q", b.String())
	}
	b.Reset()
	Warn(&b, "%s", in)
	if strings.Contains(b.String(), "]52") {
		t.Errorf("Warn printed %q", b.String())
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB",
		120 << 20: "120 MiB", 3<<30 + 100<<20: "3.1 GiB", 2 << 40: "2.0 TiB",
	} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// AgoAt is the one copy of the rule (check had its own, without "just now").
func TestAgoAt(t *testing.T) {
	now := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		0: "just now", 59 * time.Second: "just now", time.Minute: "1m ago",
		59 * time.Minute: "59m ago", time.Hour: "1h ago", 47 * time.Hour: "47h ago",
		48 * time.Hour: "2d ago", 30 * 24 * time.Hour: "30d ago",
	} {
		if got := AgoAt(now.Add(-d), now); got != want {
			t.Errorf("AgoAt(now-%v) = %q, want %q", d, got, want)
		}
	}
	if got := Ago(time.Now().Add(-3 * time.Hour)); got != "3h ago" {
		t.Errorf("Ago(3h) = %q", got)
	}
}
