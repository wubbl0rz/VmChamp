//go:build linux || darwin

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// beneathBoth runs f with ReadBeneath as it is and with the walk only (a
// kernel without openat2).
func beneathBoth(t *testing.T, f func(t *testing.T, read func(dir, rel string, max int64) ([]byte, error))) {
	t.Run("openat2", func(t *testing.T) {
		f(t, func(dir, rel string, max int64) ([]byte, error) {
			b, _, err := ReadBeneath(dir, rel, max)
			return b, err
		})
	})
	t.Run("walk", func(t *testing.T) {
		f(t, func(dir, rel string, max int64) ([]byte, error) {
			root, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			if err != nil {
				return nil, err
			}
			defer unix.Close(root)
			file, err := openBeneathWalk(root, dir, rel)
			if err != nil {
				return nil, err
			}
			defer file.Close()
			fi, err := file.Stat()
			if err != nil {
				return nil, err
			}
			if !fi.Mode().IsRegular() {
				return nil, ErrNotPlainFile
			}
			return os.ReadFile(file.Name())
		})
	})
}

// A file in a home a machine writes is read only as what it is: a symlink
// in any part below the home is refused, whether it points out of the
// home or stays in it; so is .. and an absolute path.
func TestReadBeneathNoSymlink(t *testing.T) {
	beneathBoth(t, func(t *testing.T, read func(dir, rel string, max int64) ([]byte, error)) {
		home, outside := t.TempDir(), t.TempDir()
		os.MkdirAll(filepath.Join(home, "real"), 0o700)
		os.WriteFile(filepath.Join(home, "real", "cred"), []byte("inside"), 0o600)
		os.WriteFile(filepath.Join(outside, "cred"), []byte("SECRET-outside"), 0o600)
		if b, err := read(home, "real/cred", 100); err != nil || string(b) != "inside" {
			t.Fatalf("a plain file: %q %v", b, err)
		}
		if _, err := read(home, "real/none", 100); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("no file: %v", err)
		}
		if _, err := read(home, "none/cred", 100); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("no dir: %v", err)
		}
		// The dir is a symlink: out of the home, and within it.
		os.Symlink(outside, filepath.Join(home, "out"))
		os.Symlink("real", filepath.Join(home, "in"))
		// The file is a symlink.
		os.Symlink(filepath.Join(outside, "cred"), filepath.Join(home, "real", "link"))
		os.Symlink("cred", filepath.Join(home, "real", "inlink"))
		for _, rel := range []string{"out/cred", "in/cred", "real/link", "real/inlink"} {
			b, err := read(home, rel, 100)
			if !errors.Is(err, ErrSymlinkOnPath) || b != nil {
				t.Errorf("%s: %q %v, want it refused as a symlink", rel, b, err)
			}
		}
	})
	home := t.TempDir()
	for _, rel := range []string{"", "..", "../x", "a/../../x", "/etc/passwd", "a//b", "./a"} {
		if b, _, err := ReadBeneath(home, rel, 100); err == nil {
			t.Errorf("%q read: %q", rel, b)
		}
	}
}

// Only a regular file within the size is read: no dir, no fifo (which
// must not hold the open either), no file that is too big.
func TestReadBeneathPlainFile(t *testing.T) {
	home := t.TempDir()
	os.Mkdir(filepath.Join(home, "dir"), 0o700)
	if err := unix.Mkfifo(filepath.Join(home, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "big"), []byte(strings.Repeat("x", 101)), 0o600)
	os.WriteFile(filepath.Join(home, "fits"), []byte(strings.Repeat("x", 100)), 0o600)
	for _, rel := range []string{"dir", "fifo", "big"} {
		if b, _, err := ReadBeneath(home, rel, 100); !errors.Is(err, ErrNotPlainFile) || b != nil {
			t.Errorf("%s: %d bytes, %v, want it refused", rel, len(b), err)
		}
	}
	b, mod, err := ReadBeneath(home, "fits", 100)
	if err != nil || len(b) != 100 || mod.IsZero() {
		t.Errorf("fits: %d bytes, %v, %v", len(b), mod, err)
	}
}

// A file of another user is refused. Told from the opened file: the only
// other owner a test can have without root is root's own file.
func TestReadBeneathOwner(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns /etc/hostname itself")
	}
	if _, err := os.Stat("/etc/hostname"); err != nil {
		t.Skip("no /etc/hostname")
	}
	if b, _, err := ReadBeneath("/etc", "hostname", 1<<20); !errors.Is(err, ErrNotPlainFile) || b != nil {
		t.Errorf("root's file: %q %v, want it refused", b, err)
	}
}
