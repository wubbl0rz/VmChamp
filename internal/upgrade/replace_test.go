package upgrade

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func body(s string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(s)), nil }
}

// dirFiles is what dir holds, by name: content.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, e := range es {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		m[e.Name()] = string(b)
	}
	return m
}

// The new binary takes the old one's place with its mode; nothing else
// is left in the directory.
func TestInstall(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vmchamp")
	if err := os.WriteFile(path, []byte("old"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := Install(path, "vmchamp-linux-amd64", sha256.Sum256([]byte("new")), body("new")); err != nil {
		t.Fatal(err)
	}
	if got := dirFiles(t, dir); len(got) != 1 || got["vmchamp"] != "new" {
		t.Errorf("dir: %v", got)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("mode: %v, %v", fi.Mode(), err)
	}
}

// The old file is never written: a running vmchamp keeps its file (macOS
// kills a process whose signed executable changes in place), and the new
// one is another file under the same name.
func TestInstallNewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vmchamp")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path) // as the running vmchamp holds it
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before, _ := held.Stat()
	if err := Install(path, "vmchamp-darwin-arm64", sha256.Sum256([]byte("new")), body("new")); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || os.SameFile(before, after) {
		t.Errorf("the same file after the upgrade (%v): written in place", err)
	}
	if b, _ := io.ReadAll(held); string(b) != "old" {
		t.Errorf("the old file reads %q, want it unchanged", b)
	}
}

// A refusal changes nothing: the old binary stays, no new file is left.
func TestInstallRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vmchamp")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	unchanged := func(what string) {
		t.Helper()
		if got := dirFiles(t, dir); len(got) != 1 || got["vmchamp"] != "old" {
			t.Errorf("%s: dir %v", what, got)
		}
	}
	var se *SumError
	if err := Install(path, "vmchamp-linux-amd64", sha256.Sum256([]byte("signed")), body("changed")); !errors.As(err, &se) ||
		err.Error() != "the download does not match the signed checksum: nothing changed, try again" {
		t.Errorf("changed binary: %v", err)
	}
	unchanged("changed binary")
	failing := func() (io.ReadCloser, error) { return nil, errors.New("404 Not Found") }
	if err := Install(path, "x", [32]byte{}, failing); err == nil || err.Error() != "404 Not Found" {
		t.Errorf("download fails: %v", err)
	}
	unchanged("download fails")
	broken := func() (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("half"), errReader{})), nil
	}
	if err := Install(path, "x", [32]byte{}, broken); err == nil || !strings.Contains(err.Error(), "downloading x: connection reset") {
		t.Errorf("download breaks: %v", err)
	}
	unchanged("download breaks")

	// A directory it cannot write to: before the download.
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	opened := false
	var nw *NotWritableError
	err := Install(path, "x", sha256.Sum256([]byte("new")), func() (io.ReadCloser, error) { opened = true; return body("new")() })
	if !errors.As(err, &nw) || opened || err.Error() != "cannot replace "+path+": "+dir+" is not writable for you (permission denied)" {
		t.Errorf("unwritable: %v (opened %v)", err, opened)
	}
	unchanged("unwritable")
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
