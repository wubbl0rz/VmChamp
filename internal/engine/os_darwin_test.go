package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// copyDisk clones: the copy has the content, dst's mode, and is its own.
func TestCloneFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	os.WriteFile(src, bytes.Repeat([]byte("x"), 1<<20), 0o644)
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := cloneFile(out, in); err != nil {
		t.Skipf("no clonefile on %s: %v", dir, err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() != 1<<20 || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	if err := copyDisk(src, filepath.Join(dir, "two")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("y"), 0o644)
	if b, _ := os.ReadFile(filepath.Join(dir, "two")); len(b) != 1<<20 || b[0] != 'x' {
		t.Errorf("%d bytes, the source's change shows", len(b))
	}
	if es, _ := os.ReadDir(dir); len(es) != 3 {
		t.Errorf("left behind: %v", es)
	}
}
