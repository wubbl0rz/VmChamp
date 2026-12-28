package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The disk of a home's Nix store counts with the home, and goes with it;
// the one of another home stays.
func TestHomeNixDisk(t *testing.T) {
	homes := t.TempDir()
	home := filepath.Join(homes, "web-1234abcd")
	other := filepath.Join(homes, "web-1234abce"+project.NixDiskExt)
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	bare, err := homeUsage(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{home + project.NixDiskExt, other} {
		if err := os.WriteFile(f, make([]byte, 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := homeUsage(context.Background(), home); err != nil || n < bare+1<<20 {
		t.Errorf("usage %d, %v; the bare home %d", n, err, bare)
	}
	if err := removeHome(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(homes)
	if len(ents) != 1 || ents[0].Name() != filepath.Base(other) {
		t.Errorf("left: %v", ents)
	}
}
