package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenDirNoFollow(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "a", "proj")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := OpenDirNoFollow(real)
	if err != nil {
		t.Fatalf("a real dir: %v", err)
	}
	same, err := SameDir(f, real)
	f.Close()
	if err != nil || !same {
		t.Fatalf("SameDir = %v, %v", same, err)
	}

	// The user's own link on the way: refused here (the caller resolves
	// it once and records the real path).
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDirNoFollow(filepath.Join(link, "proj")); !errors.Is(err, ErrSymlinkOnPath) {
		t.Fatalf("through a link: %v, want ErrSymlinkOnPath", err)
	}

	// A part swapped for a link after the path was recorded (a machine
	// writing in a parent): refused, and the error names it.
	elsewhere := filepath.Join(root, "elsewhere", "proj")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "a"), filepath.Join(root, "a.old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	_, err = OpenDirNoFollow(real)
	if !errors.Is(err, ErrSymlinkOnPath) {
		t.Fatalf("swapped: %v, want ErrSymlinkOnPath", err)
	}
	if want := filepath.Join(root, "a"); !strings.Contains(err.Error(), want+" is a symlink") {
		t.Errorf("error %q does not name %s", err, want)
	}
	// The last part a link.
	os.Remove(filepath.Join(root, "a"))
	os.Rename(filepath.Join(root, "a.old"), filepath.Join(root, "a"))
	os.Rename(real, real+".old")
	os.Symlink(elsewhere, real)
	if _, err := OpenDirNoFollow(real); !errors.Is(err, ErrSymlinkOnPath) {
		t.Fatalf("last part a link: %v, want ErrSymlinkOnPath", err)
	}
	// Not clean, not absolute.
	for _, p := range []string{"rel/dir", root + "/a/../a"} {
		if _, err := OpenDirNoFollow(p); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
}

// TestOpenWalk is the fallback without openat2.
func TestOpenWalk(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.MkdirAll(filepath.Join(root, "x", "y"), 0o755)
	os.Symlink(filepath.Join(root, "x"), filepath.Join(root, "l"))
	f, err := openDirFallback(filepath.Join(root, "x", "y"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := openDirFallback(filepath.Join(root, "l", "y")); !errors.Is(err, ErrSymlinkOnPath) {
		t.Fatalf("%v, want ErrSymlinkOnPath", err)
	}
}
