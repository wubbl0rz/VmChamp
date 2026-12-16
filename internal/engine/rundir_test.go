package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shortRun is dir as a test's runtime dir, or a new one under /tmp where
// dir leaves too little of sun_path (104 bytes on macOS, whose $TMPDIR
// is /var/folders/...; a long $TMPDIR on Linux) for its sockets.
func shortRun(t *testing.T, dir string) string {
	t.Helper()
	if len(dir)+len("/vmchamp-4294967295/0123456789ab/")+sockNameMax < sunPathMax {
		return dir
	}
	d, err := os.MkdirTemp("/tmp", "vc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// A runtime dir too long for its longest socket is refused, by the limit
// of the OS that runs the test.
func TestRunDirTooLong(t *testing.T) {
	base := t.TempDir()
	os.Chmod(base, 0o700)
	long := filepath.Join(base, strings.Repeat("x", sunPathMax-len(base)-sockNameMax))
	if _, err := runDirMake(base, long); err == nil || !strings.Contains(err.Error(), "too long for unix sockets") {
		t.Errorf("long dir taken: %v", err)
	}
	short := filepath.Join(base, "ab")
	if _, err := runDirMake(base, short); err != nil {
		t.Error(err)
	}
}

// On a Mac every socket in a runtime dir fits macOS's 104-byte sun_path
// for user names up to 23 characters.
func TestDarwinRunDirFits(t *testing.T) {
	const darwinSunPath = 104
	home := "/Users/" + strings.Repeat("n", 23)
	dir := runDirIn(filepath.Join(darwinRunDir(home), "vmchamp"), "some-machine")
	if n := len(dir) + 1 + sockNameMax; n >= darwinSunPath {
		t.Errorf("%s: %d bytes with its longest socket", dir, n)
	}
	if got, want := len(filepath.Join(runDirIn(filepath.Join(darwinRunDir("/Users/n"), "vmchamp"), "x"), "vsock", "vsock-vu.sock")), 76; got != want {
		t.Errorf("longest socket without the name: %d bytes, the comment says %d", got, want)
	}
}
