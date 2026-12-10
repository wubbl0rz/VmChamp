package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNixVolume(t *testing.T) {
	home := t.TempDir()
	if v, err := nixVolume(home, "build,mise"); err != nil || v != "" {
		t.Fatalf("without nix: %q, %v; want none", v, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".nix")); !os.IsNotExist(err) {
		t.Fatalf("without nix, .nix made: %v", err)
	}
	v, err := nixVolume(home, "build,nix")
	if want := filepath.Join(home, ".nix") + ":/nix"; err != nil || v != want {
		t.Fatalf("with nix: %q, %v; want %q", v, err, want)
	}
	if fi, err := os.Lstat(filepath.Join(home, ".nix")); err != nil || !fi.IsDir() {
		t.Fatalf(".nix not made: %v", err)
	}
	// Again: the dir is there.
	if v2, err := nixVolume(home, "nix"); err != nil || v2 != v {
		t.Fatalf("again: %q, %v", v2, err)
	}
}

// The machine writes its home: a symlink there must not mount a host dir
// of the user's on /nix.
func TestNixVolumeRefusesSymlink(t *testing.T) {
	home, secret := t.TempDir(), t.TempDir()
	if err := os.Symlink(secret, filepath.Join(home, ".nix")); err != nil {
		t.Fatal(err)
	}
	v, err := nixVolume(home, "nix")
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("symlink: %q, %v; want refused", v, err)
	}
	file := t.TempDir()
	if err := os.WriteFile(filepath.Join(file, ".nix"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := nixVolume(file, "nix"); err == nil {
		t.Fatal("a file .nix: not refused")
	}
}
