package guest

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

// The watch leaves out the clipboard at its start (the first frame) and
// copies that are no text; wl-paste's per-copy command (copied) frames
// what it gets.
func TestPlasmaCopied(t *testing.T) {
	var in bytes.Buffer
	for _, c := range []struct{ state, text string }{
		{"data", "at the start"}, {"data", "eins"}, {"nil", ""}, {"data", "a\xff"}, {"sensitive", "pw"}, {"data", "zwei"},
	} {
		if err := plasmaCopied(strings.NewReader(c.text), &in, c.state); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := forwardFrames(bufio.NewReader(&in), &out); err == nil {
		t.Error("forwardFrames ended without io.EOF")
	}
	if got := out.String(); got != "4\neins4\nzwei" {
		t.Errorf("forwarded %q", got)
	}
}
