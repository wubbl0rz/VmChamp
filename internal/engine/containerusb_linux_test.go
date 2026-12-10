package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// walkDev finds files in subdirs too with their link count, never
// follows a link; removeInDev removes files and empty dirs by dir fds.
func TestWalkDevRemove(t *testing.T) {
	dir := t.TempDir()
	out := t.TempDir()
	for _, d := range []string{"bus/usb/001/x/y"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := filepath.Join(dir, "bus/usb/001/005")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f, filepath.Join(dir, "bus/usb/001/x/y/k")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	var entries []usbEntry
	if err := walkDev(fd, "", st.Dev, 0, &entries); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range entries {
		paths = append(paths, e.Path)
		if e.Path == "bus/usb/001/x/y/k" && e.Nlink != 2 {
			t.Errorf("%s: nlink %d", e.Path, e.Nlink)
		}
	}
	slices.Sort(paths)
	wantPaths := []string{"bus", "bus/usb", "bus/usb/001", "bus/usb/001/005", "bus/usb/001/x", "bus/usb/001/x/y", "bus/usb/001/x/y/k", "out"}
	if !slices.Equal(paths, wantPaths) {
		t.Errorf("found %q", paths)
	}
	for _, p := range usbSweep(entries, nil) {
		if err := removeInDev(fd, p); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "bus/usb/001")); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(out, "keep")); err != nil {
		t.Error("followed the link:", err)
	}
	if err := removeInDev(fd, "out/keep"); err == nil {
		t.Error("removed through a link")
	}
}
