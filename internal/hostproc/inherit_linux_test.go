package hostproc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A file this process got without close-on-exec (as from a script's
// flock) does not reach a program it starts after InheritNothing; one
// passed on by ExtraFiles does.
func TestInheritNothing(t *testing.T) {
	f := filepath.Join(t.TempDir(), "slot.lock")
	os.WriteFile(f, nil, 0o600)
	fd, err := syscall.Open(f, syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	open := func(extra ...*os.File) bool {
		c := exec.Command("sh", "-c", "ls -l /proc/self/fd/ || true")
		c.ExtraFiles = extra
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(out), f)
	}
	if !open() {
		t.Fatal("the child did not get the file even before: the test proves nothing")
	}
	InheritNothing()
	if open() {
		t.Error("the child still gets the file")
	}
	passed, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	defer passed.Close()
	InheritNothing()
	if !open(passed) {
		t.Error("a file passed on by ExtraFiles does not arrive")
	}
}
