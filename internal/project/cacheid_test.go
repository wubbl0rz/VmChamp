package project

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The default cache dir has no ID, by whatever path; another has one of
// its own, the same whatever the config dir is.
func TestCacheID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, x := range []string{DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	if id := CacheID(); id != "" {
		t.Fatalf("default cache dir: ID %q", id)
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	if id := CacheID(); id != "" {
		t.Errorf("XDG_CACHE_HOME=~/.cache: ID %q", id)
	}
	// A link to the default cache dir is the default one.
	if err := os.MkdirAll(filepath.Join(home, ".cache", "vmchamp"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(filepath.Join(home, ".cache"), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", link)
	if id := CacheID(); id != "" {
		t.Errorf("a link to ~/.cache: ID %q", id)
	}

	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "c"))
	c := CacheID()
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(c) {
		t.Errorf("XDG_CACHE_HOME=~/c: ID %q", c)
	}
	// Its own config dir, the same cache dir: the same ID.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	if id := CacheID(); id != c {
		t.Errorf("another config dir: ID %q, want %q", id, c)
	}
	t.Setenv(DirEnv, filepath.Join(home, "a"))
	a := CacheID()
	t.Setenv(DirEnv, filepath.Join(home, "b"))
	if b := CacheID(); a == "" || b == "" || a == b || a == c {
		t.Errorf("VMCHAMP_DIR a: %q, b: %q, XDG_CACHE_HOME c: %q", a, b, c)
	}
	if a != CacheHash(home, filepath.Join(home, "a", "cache")) {
		t.Errorf("CacheID %q is not CacheHash of its cache dir", a)
	}
}
