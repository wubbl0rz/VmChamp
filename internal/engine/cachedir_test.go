package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecureCacheRoot(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	if err := SecureCacheRoot(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "vmchamp")
	for _, d := range []string{cache, dir} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v, want 0700", d, fi.Mode(), err)
		}
	}
	// An older vmchamp's 0755, or one open to the group: made private.
	for _, mode := range []os.FileMode{0o755, 0o775, 0o777} {
		os.Chmod(dir, mode)
		if err := SecureCacheRoot(); err != nil {
			t.Fatalf("%o: %v", mode, err)
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Errorf("%o: now %o", mode, fi.Mode().Perm())
		}
	}
	// Another user's: refused, left alone.
	os.Chmod(dir, 0o755)
	err := secureDir(dir, os.Getuid()+1)
	if err == nil || !strings.Contains(err.Error(), "not to you") {
		t.Errorf("another's: %v", err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o755 {
		t.Errorf("another's was changed to %o", fi.Mode().Perm())
	}
	// Not a dir.
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o600)
	if err := secureDir(f, os.Getuid()); err == nil {
		t.Error("took a file")
	}
}
