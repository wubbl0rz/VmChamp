package usbd

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Listen's socket is open to every user whatever the umask, by the umask
// at bind (no chmod that follows a link); the umask is the old one after.
func TestListenMode(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o666 {
		t.Errorf("socket %v, want a socket 0666", fi.Mode())
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Errorf("the link's target became %v", fi.Mode())
	}
	if now := syscall.Umask(0o077); now != 0o077 {
		t.Errorf("umask %o after Listen, want 077", now)
	}
}
