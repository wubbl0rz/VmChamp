package fork

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The links into the Nix store stay here only when the store is a disk
// beside the home, which does not go along.
func TestNixLinks(t *testing.T) {
	home := filepath.Join(t.TempDir(), "web-1234abcd")
	for _, d := range []string{".local/state/nix/profiles", ".local/state/other"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/nowhere", filepath.Join(home, ".nix-profile")); err != nil {
		t.Fatal(err)
	}
	st, err := MeasurePart(PartHome, home)
	if err != nil || len(st.Left) != 0 {
		t.Errorf("store in the home: left %v, %v", st.Left, err)
	}
	if err := os.WriteFile(home+project.NixDiskExt, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err = MeasurePart(PartHome, home); err != nil || !slices.Equal(st.Left, []string{".local/state/nix", ".nix-profile"}) {
		t.Errorf("store on a disk: left %v, %v", st.Left, err)
	}
	if st, err = MeasurePart(PartDir, home); err != nil || len(st.Left) != 0 {
		t.Errorf("another part: left %v, %v", st.Left, err)
	}
}
