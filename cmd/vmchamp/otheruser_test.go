package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// On a shared engine another user's project may be under an unreadable
// home (EL's 0700): the place check skips it instead of failing every
// start with "permission denied"; readable ones still count.
func TestPlaceOtherUsersMachine(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	base := t.TempDir()
	u1 := filepath.Join(base, "u1")
	theirs := filepath.Join(u1, "pd")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(u1, 0); err != nil { // as another user's home of 0700 is to us
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(u1, 0o755) })
	mine := filepath.Join(base, "u2", "qd")
	readable := filepath.Join(base, "shared", "sd")
	for _, d := range []string{mine, readable} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := &project.Project{Dir: mine, Name: "qd"}
	ms := []engine.Machine{
		{Name: "vmchamp-pd", Labels: map[string]string{engine.ProjectLabel: theirs}},
		{Name: "vmchamp-sd", Labels: map[string]string{engine.ProjectLabel: readable}},
	}
	// Unfiltered, CheckPlace fails (the bug this guards against).
	var all []project.Other
	for _, m := range ms {
		all = append(all, project.Other{Dir: m.Labels[engine.ProjectLabel], Name: project.NameOf(m.Name)})
	}
	if err := project.CheckPlace(p, all); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("unfiltered (the bug): %v", err)
	}
	others := placeOthers(p, ms)
	if len(others) != 1 || others[0].Dir != readable {
		t.Fatalf("others: %+v", others)
	}
	if err := project.CheckPlace(p, others); err != nil {
		t.Errorf("check place: %v", err)
	}
	// A readable one still refuses a project inside it.
	inside := &project.Project{Dir: filepath.Join(readable, "sub"), Name: "sub"}
	os.MkdirAll(inside.Dir, 0o755)
	if err := project.CheckPlace(inside, placeOthers(inside, ms)); err == nil {
		t.Error("a project in another machine's readable directory passes")
	}
}
