package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The user's symlinks to a project are followed once, when the machine is
// made (recorded as ProjectRealLabel); a later start refuses when the
// directory leads elsewhere.
func TestCheckProjectReal(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "disk", "src", "app")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "code")
	if err := os.Symlink(filepath.Join(root, "disk", "src"), link); err != nil {
		t.Fatal(err)
	}
	p := &project.Project{Name: "app", Dir: filepath.Join(link, "app")}
	got, err := realDir(p.Dir)
	if err != nil || got != real {
		t.Fatalf("realDir = %q, %v; want %q", got, err, real)
	}
	m := &engine.Machine{Name: "vmchamp-app", Labels: map[string]string{engine.ProjectLabel: p.Dir, engine.ProjectRealLabel: got}}
	if err := checkProjectReal(p, m); err != nil {
		t.Fatalf("the same place: %v", err)
	}

	// The link now leads elsewhere: refused.
	other := filepath.Join(root, "other", "app")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Remove(link)
	if err := os.Symlink(filepath.Join(root, "other"), link); err != nil {
		t.Fatal(err)
	}
	err = checkProjectReal(p, m)
	if err == nil || !strings.Contains(err.Error(), "now leads to "+tildePath(other)) || !strings.Contains(err.Error(), "vmchamp rm -m app") {
		t.Fatalf("swapped: %v", err)
	}
	for _, m := range []*engine.Machine{nil, {Name: "vmchamp-app", Labels: map[string]string{engine.ProjectLabel: p.Dir}}} {
		if err := checkProjectReal(p, m); err != nil {
			t.Errorf("%v: %v", m, err)
		}
	}
	colon := filepath.Join(root, "a:b")
	os.MkdirAll(colon, 0o755)
	os.Symlink(colon, filepath.Join(root, "c"))
	if _, err := realDir(filepath.Join(root, "c")); err == nil || !strings.Contains(err.Error(), `":"`) {
		t.Errorf("colon: %v", err)
	}
}
