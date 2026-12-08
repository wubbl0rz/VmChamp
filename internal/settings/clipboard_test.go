package settings

import (
	"strings"
	"testing"
)

// clipboard: yes by default and then not written; quiet and no are
// written and read back; changing it is no new machine (not in VM).
func TestClipboardSetting(t *testing.T) {
	s, err := Parse([]byte("backend = \"container\"\n"))
	if err != nil || s.Clipboard != ClipboardYes {
		t.Fatalf("default: %+v %v", s, err)
	}
	if strings.Contains(string(s.Format("/p")), "clipboard") {
		t.Errorf("yes is written:\n%s", s.Format("/p"))
	}
	for _, c := range []Clipboard{ClipboardQuiet, ClipboardNo} {
		line := "clipboard = \"" + c.String() + "\""
		s, err = Parse([]byte("backend = \"container\"\n" + line + "\n"))
		if err != nil || s.Clipboard != c {
			t.Fatalf("%s: %+v %v", line, s, err)
		}
		f := s.Format("/p")
		if !strings.Contains(string(f), "\n"+line+"\n") {
			t.Errorf("%s is not written:\n%s", line, f)
		}
		if back, err := Parse(f); err != nil || back.Clipboard != c {
			t.Errorf("%s read back: %v %v", line, back.Clipboard, err)
		}
	}
	if s, err := Parse([]byte("backend = \"container\"\nclipboard = \"yes\"\n")); err != nil || s.Clipboard != ClipboardYes {
		t.Errorf("clipboard=yes: %v", err)
	}
	if _, ok := s.VM()["clipboard"]; ok {
		t.Error("clipboard makes a new machine")
	}
	for _, bad := range []string{"x", "false", "true", "Quiet"} {
		if _, err := Parse([]byte("backend = \"container\"\nclipboard = \"" + bad + "\"\n")); err == nil {
			t.Errorf("clipboard=%s: no error", bad)
		}
	}
}
