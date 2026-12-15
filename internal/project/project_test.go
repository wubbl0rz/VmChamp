package project

import (
	"os"
	"path/filepath"
	"testing"
)

// The one IsFile.
func TestIsFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f")
	os.WriteFile(f, nil, 0o600)
	os.Symlink(f, filepath.Join(dir, "link"))
	os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "dangling"))
	for name, want := range map[string]bool{"f": true, "link": true, "dangling": false, "gone": false, ".": false} {
		if got := IsFile(filepath.Join(dir, name)); got != want {
			t.Errorf("IsFile(%s) = %v", name, got)
		}
	}
}

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"proj-dev":   "proj-dev",
		"My Project": "my-project",
		"foo.bar_1":  "foo-bar_1",
		"--x--":      "x",
		"1abc":       "project",
		"":           "project",
		"äöü":        "project",
	} {
		if got := Sanitize(in, "project"); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	root := filepath.Join(t.TempDir(), "My App")
	sub := filepath.Join(root, "src", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	p, err := Find(sub)
	if err != nil || p.Dir != sub || p.Name != "pkg" {
		t.Errorf("sub: got %+v, %v", p, err)
	}

	p, err = Find(root)
	if err != nil || p.Dir != root || p.Name != "my-app" {
		t.Errorf("root: got %+v, %v", p, err)
	}
	// The test's XDG_CONFIG_HOME is a setup of its own (SetupID).
	if p.VM() != "vmchamp-"+SetupID()+"-my-app" || SetupID() == "" {
		t.Errorf("name: %s", p.VM())
	}
}

func TestRemoveHomeReadOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	mod := filepath.Join(dir, "go", "pkg", "mod", "x@v1")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, ".gitattributes"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{mod, filepath.Dir(mod)} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveHome(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("home still there: %v", err)
	}
}
