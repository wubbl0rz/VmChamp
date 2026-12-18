package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The guest dirs of other builds are old; this build's own, and files,
// are not.
func TestOldGuestBinaries(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("VMCHAMP_DIR", cache)
	root, err := CacheRoot()
	if err != nil {
		t.Fatal(err)
	}
	if dirs, size, err := OldGuestBinaries(); err != nil || dirs != nil || size != 0 {
		t.Fatalf("no guest folder: %v %d %v", dirs, size, err)
	}
	saved := guestBinaries
	t.Cleanup(func() { guestBinaries = saved })
	own := []byte("this build")
	guestBinaries = map[string][]byte{"arm64": own}
	g := filepath.Join(root, "guest")
	for _, d := range []string{guestDirName(own), "0123456789abcdef", "new-123"} {
		if err := os.MkdirAll(filepath.Join(g, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(g, d, "vmchamp"), make([]byte, 8192), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(g, "stray"), nil, 0o600)
	dirs, size, err := OldGuestBinaries()
	want := []string{filepath.Join(g, "0123456789abcdef"), filepath.Join(g, "new-123")}
	if err != nil || !slices.Equal(dirs, want) || size < 2*8192 {
		t.Fatalf("got %v %d %v, want %v", dirs, size, err, want)
	}
	if err := RemoveGuestBinaries(dirs); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(g); len(es) != 2 {
		t.Errorf("left %v, want the own dir and the file", es)
	}
}
