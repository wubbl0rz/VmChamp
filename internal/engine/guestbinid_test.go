package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// GuestBinID is the name of the dir a vm boots with (fillGuestBin): what
// tells a vm with the binary of another vmchamp.
func TestGuestBinID(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "vmchamp")
	if err := os.WriteFile(exe, []byte("a binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := guestBinExe
	guestBinExe = func(string) (string, error) { return exe, nil }
	t.Cleanup(func() { guestBinExe = old })
	dir, err := fillGuestBin(t.TempDir(), exe)
	if err != nil {
		t.Fatal(err)
	}
	id, err := GuestBinID("")
	if err != nil || id != filepath.Base(dir) {
		t.Errorf("GuestBinID %q, %v; the dir is %s", id, err, dir)
	}
	os.WriteFile(exe, []byte("another binary"), 0o755)
	if other, _ := GuestBinID(""); other == id {
		t.Error("another binary has the same name")
	}
}
