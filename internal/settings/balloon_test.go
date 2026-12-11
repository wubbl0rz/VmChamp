package settings

import (
	"strings"
	"testing"
)

// The balloon is on unless the settings say balloon=false; Format writes
// it for a VM only.
func TestBalloon(t *testing.T) {
	s, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n"))
	if err != nil || !s.Balloon || s.VM()["balloon"] != "true" {
		t.Fatalf("default: %+v %v", s, err)
	}
	s, err = Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\nballoon = false\n"))
	if err != nil || s.Balloon || s.VM()["balloon"] != "false" {
		t.Fatalf("off: %+v %v", s, err)
	}
	if !strings.Contains(string(s.Format("/p")), "\nballoon = false\n") {
		t.Errorf("Format:\n%s", s.Format("/p"))
	}
	if _, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\nballoon = \"no\"\n")); err == nil {
		t.Error("balloon=no taken")
	}
	c, err := Parse([]byte("backend = \"container\"\nballoon = true\n"))
	if err != nil || c.Balloon || strings.Contains(string(c.Format("/p")), "balloon") {
		t.Errorf("container: %+v %v", c, err)
	}
	if !Defaults(Host{}).Balloon {
		t.Error("Defaults: no balloon")
	}
}
