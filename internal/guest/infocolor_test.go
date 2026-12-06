package guest

import (
	"bytes"
	"strings"
	"testing"
)

// On a terminal the mode is in its color (ui.Mode); else, and in JSON,
// plain.
func TestWriteInfoColor(t *testing.T) {
	in := &Info{Name: "m", Backend: "vm", Version: "v1"}
	setNetwork(in, "filtered", "", "10.0.3.1")
	var b bytes.Buffer
	WriteInfo(&b, in, false, false, true)
	if !strings.Contains(b.String(), "    network     \x1b[01;38;5;221mfiltered\x1b[0m · rules") {
		t.Errorf("colored:\n%q", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, true, false, true)
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("json colored:\n%q", b.String())
	}
}
