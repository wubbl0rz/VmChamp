package settings

import (
	"slices"
	"strings"
	"testing"
)

// notify: yes by default and then not written; no is written and read
// back; changing it is no new machine (not in VM); setup and the form
// take yes and no.
func TestNotifySetting(t *testing.T) {
	s, err := Parse([]byte("backend = \"container\"\n"))
	if err != nil || s.NoNotify {
		t.Fatalf("default: %+v %v", s, err)
	}
	if strings.Contains(string(s.Format("/p")), "notify") {
		t.Errorf("yes is written:\n%s", s.Format("/p"))
	}
	s, err = Parse([]byte("backend = \"container\"\nnotify = \"no\"\n"))
	if err != nil || !s.NoNotify {
		t.Fatalf("no: %+v %v", s, err)
	}
	f := s.Format("/p")
	if !strings.Contains(string(f), "\nnotify = \"no\"\n") {
		t.Errorf("no is not written:\n%s", f)
	}
	if back, err := Parse(f); err != nil || !back.NoNotify {
		t.Errorf("read back: %v %v", back.NoNotify, err)
	}
	if s, err := Parse([]byte("backend = \"container\"\nnotify = \"yes\"\n")); err != nil || s.NoNotify {
		t.Errorf("notify=yes: %v", err)
	}
	if _, ok := s.VM()["notify"]; ok {
		t.Error("notify makes a new machine")
	}
	for _, bad := range []string{"x", "quiet", "true", "Yes"} {
		if _, err := Parse([]byte("backend = \"container\"\nnotify = \"" + bad + "\"\n")); err == nil {
			t.Errorf("notify=%s: no error", bad)
		}
	}
	h := Host{VMs: true, Engine: true}
	var set Settings
	if err := set.Set(h, "notify", " No "); err != nil || !set.NoNotify {
		t.Errorf("setup notify=No: %v %v", set.NoNotify, err)
	}
	if err := set.Set(h, "notify", "quiet"); err == nil || !set.NoNotify {
		t.Errorf("setup notify=quiet: %v %v", set.NoNotify, err)
	}
	if err := set.Set(h, "notify", "yes"); err != nil || set.NoNotify {
		t.Errorf("setup notify=yes: %v %v", set.NoNotify, err)
	}
	if got := KeyValues(h, "notify"); !slices.Equal(got, []string{"yes", "no"}) {
		t.Errorf("values %q", got)
	}
	if KeyHelp("notify") == "" {
		t.Error("no help for notify")
	}
	row := rowNamed(advancedRows(&set, h), "notify")
	for _, step := range []struct {
		d    int
		want string
	}{{-1, "no"}, {-1, "no"}, {1, "yes"}, {0, "no"}, {0, "yes"}} {
		if row.Move(step.d); row.Value() != step.want {
			t.Errorf("Move(%d) %s, want %s", step.d, row.Value(), step.want)
		}
	}
	if err := set.Set(h, "notify", " NO "); err != nil || !set.NoNotify {
		t.Errorf("setup notify= NO : %v %v", set.NoNotify, err)
	}
	if err := set.Set(h, "notify", "maybe"); err == nil || !set.NoNotify {
		t.Errorf("setup notify=maybe: %v %v", set.NoNotify, err)
	}
}
