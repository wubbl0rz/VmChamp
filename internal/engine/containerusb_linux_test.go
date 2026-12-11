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

// A dir deeper than maxDevDepth, or one the helper cannot open, in the
// machine's /dev (root there makes them): sweepDev still removes what
// it found (a stray file in a bus dir), then fails, so the caller fails
// closed (audit2 USB-11). Before, the walk error came first and
// nothing was removed, every time.
func TestSweepDevDeepTree(t *testing.T) {
	for _, hostile := range []string{"deep", "unreadable"} {
		t.Run(hostile, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "bus/usb/001"), 0o755); err != nil {
				t.Fatal(err)
			}
			stray := filepath.Join(dir, "bus/usb/001/x")
			if err := os.WriteFile(stray, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			switch hostile {
			case "deep":
				deep := filepath.Join(dir, "a")
				for range maxDevDepth + 6 {
					deep = filepath.Join(deep, "a")
				}
				if err := os.MkdirAll(deep, 0o755); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if os.Geteuid() == 0 {
					t.Skip("root reads every dir")
				}
				locked := filepath.Join(dir, "locked")
				if err := os.Mkdir(locked, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(locked, 0o755) })
			}
			fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			err = sweepDev(fd, nil)
			if err == nil {
				t.Error("no error: the hidden part counts as swept")
			}
			if _, serr := os.Lstat(stray); !os.IsNotExist(serr) {
				t.Errorf("stray file kept (%v; sweep error %v)", serr, err)
			}
		})
	}
}
