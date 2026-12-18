package guest

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// KWin's socket is the first free wayland-N, not always wayland-0; a lock
// file or a dead socket does not count.
func TestWaylandUp(t *testing.T) {
	dir := t.TempDir()
	if waylandUp(dir) {
		t.Fatal("up in an empty dir")
	}
	os.WriteFile(filepath.Join(dir, "wayland-1.lock"), nil, 0o600)
	dead, err := net.Listen("unix", filepath.Join(dir, "wayland-0"))
	if err != nil {
		t.Fatal(err)
	}
	dead.(*net.UnixListener).SetUnlinkOnClose(false)
	dead.Close()
	if waylandUp(dir) {
		t.Fatal("up with a dead socket and a lock file")
	}
	l, err := net.Listen("unix", filepath.Join(dir, "wayland-1"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !waylandUp(dir) {
		t.Fatal("not up with KWin on wayland-1")
	}
}
