package engine

import (
	"path/filepath"
	"strings"
	"testing"
)

// Another setup's auth files never share the default setup's dir
// (weekly3-F1): a test setup with a login machine would else overwrite or
// hand on the user's real token.
func TestAuthSubOf(t *testing.T) {
	home := "/home/u"
	if got := authSubOf(home, filepath.Join(home, ".config", "vmchamp")); got != "" {
		t.Fatalf("default setup: %q, want none", got)
	}
	a := authSubOf(home, "/var/tmp/x/config")
	b := authSubOf(home, "/var/tmp/y/config")
	if !strings.HasPrefix(a, "setup-") || len(a) != len("setup-")+12 {
		t.Fatalf("other setup: %q, want setup-<12 hex>", a)
	}
	if a == b {
		t.Fatalf("two setups share %q", a)
	}
	if a != authSubOf(home, "/var/tmp/x/config/") {
		t.Fatal("the same setup gives two dirs")
	}
}

func TestAuthDirPerSetup(t *testing.T) {
	run := t.TempDir()
	t.Setenv(TestUserRunEnv, run)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	def, err := AuthDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMCHAMP_DIR", filepath.Join(t.TempDir(), "v"))
	other, err := AuthDir()
	if err != nil {
		t.Fatal(err)
	}
	if def == other || !strings.Contains(other, "setup-") {
		t.Fatalf("default %s, other %s", def, other)
	}
}
