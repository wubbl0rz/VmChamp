package guest

import (
	"strings"
	"testing"
)

func TestPlasmaPaste(t *testing.T) {
	var got []string
	plasmaClipboard = func(s string) error { got = append(got, s); return nil }
	t.Cleanup(func() { plasmaClipboard = sessionClipboardSet })
	if err := plasmaPaste(strings.NewReader("grüß\ndich")); err != nil || len(got) != 1 || got[0] != "grüß\ndich" {
		t.Fatalf("err %v, got %q", err, got)
	}
	for name, in := range map[string]string{
		"too big": strings.Repeat("x", PlasmaPasteMax+1),
		"binary":  "\xff\x00",
		"NUL":     "a\x00b",
	} {
		if err := plasmaPaste(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(got) != 1 {
		t.Errorf("set the clipboard %d times, want 1", len(got))
	}
}
