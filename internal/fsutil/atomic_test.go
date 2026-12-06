package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "f.json")
	if err := WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	fi, _ := os.Stat(path)
	if err != nil || string(b) != "two\n" || fi.Mode().Perm() != 0o644 {
		t.Errorf("%q %v %v", b, fi.Mode(), err)
	}
	// A failed write leaves the old file and no temp file.
	if err := WriteFrom(path, iotest.ErrReader(errors.New("cut off")), 0o644); err == nil {
		t.Error("no error")
	}
	if b, _ := os.ReadFile(path); string(b) != "two\n" {
		t.Errorf("after a failed write: %q", b)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left in the dir: %v", entries)
	}
}

// A dir made for a file only the user reads is only the user's (HF-4);
// for one others read, 0755.
func TestWriteFileDirMode(t *testing.T) {
	dir := t.TempDir()
	for file, want := range map[os.FileMode]os.FileMode{0o600: 0o700, 0o644: 0o755} {
		path := filepath.Join(dir, file.String(), "sub", "f")
		if err := WriteFile(path, nil, file); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
			if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != want {
				t.Errorf("file %v: dir %s %v, want %v (%v)", file, d, fi.Mode(), want, err)
			}
		}
	}
}
