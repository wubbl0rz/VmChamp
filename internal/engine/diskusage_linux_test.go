package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// sparse writes a file of apparent size 64 MiB with only 4 KiB of data.
func sparse(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 4096), 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

// A vm machine's size is what its files take (blocks), not their apparent
// size; links are not followed and a hard link counts once.
func TestVMDiskUsage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := vmDir("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sparse(t, filepath.Join(dir, vmOverlayFile))
	big := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(big, make([]byte, 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(big, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, vmOverlayFile), filepath.Join(dir, "hard")); err != nil {
		t.Fatal(err)
	}
	n, err := VMBackend{}.DiskUsage(context.Background(), "app")
	if err != nil {
		t.Fatal(err)
	}
	if n <= 0 || n >= 1<<20 {
		t.Errorf("size %d, want the allocated blocks (> 0, < 1 MiB), not 64 MiB nor the linked 8 MiB", n)
	}
}

// Without the dir, or past the deadline, there is no size.
func TestTreeSizeErrors(t *testing.T) {
	if _, err := TreeSize(context.Background(), filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Error("a missing dir has a size")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TreeSize(ctx, dir); err == nil {
		t.Error("an ended walk has a size")
	}
	if _, err := MachineUsage(context.Background(), &Machine{Name: "x/y", Backend: BackendVM}); err == nil {
		t.Error("a bad machine name has a size")
	}
}
