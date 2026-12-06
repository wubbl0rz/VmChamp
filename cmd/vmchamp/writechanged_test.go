package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// status --ssh-config rewrote the machine's known_hosts and ssh config
// each time (e2e status-writes-nothing): the same content is left alone.
func TestWriteChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.known_hosts")
	if err := writeChanged(path, []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := writeChanged(path, []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(old) {
		t.Errorf("the same content was written again (mtime %v)", fi.ModTime())
	}
	if err := writeChanged(path, []byte("b\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "b\n" {
		t.Errorf("new content not written: %q", b)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeChanged(path, []byte("b\n")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
}
