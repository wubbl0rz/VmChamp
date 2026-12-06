package settings

import (
	"strings"
	"testing"
)

// clipboard: on by default, only its opt-out written; changing it is no
// new machine (not in VM).
func TestClipboardSetting(t *testing.T) {
	s, err := Parse([]byte("backend=docker\n"))
	if err != nil || s.NoClipboard {
		t.Fatalf("default: %+v %v", s, err)
	}
	if strings.Contains(string(s.Format("/p")), "clipboard") {
		t.Errorf("on is written:\n%s", s.Format("/p"))
	}
	s, err = Parse([]byte("backend=docker\nclipboard=false\n"))
	if err != nil || !s.NoClipboard {
		t.Fatalf("clipboard=false: %+v %v", s, err)
	}
	if !strings.Contains(string(s.Format("/p")), "\nclipboard=false\n") {
		t.Errorf("off is not written:\n%s", s.Format("/p"))
	}
	if _, ok := s.VM()["clipboard"]; ok {
		t.Error("clipboard makes a new machine")
	}
	if _, err := Parse([]byte("backend=docker\nclipboard=x\n")); err == nil {
		t.Error("clipboard=x: no error")
	}
}
