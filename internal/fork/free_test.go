package fork

import (
	"os"
	"path/filepath"
	"testing"
)

// Two dirs of one filesystem are one; a rename does not replace what is
// there, an empty dir neither; the room is known (Linux and macOS).
func TestSameFSRename(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if !SameFS(a, b) {
		t.Errorf("%s and %s: not one filesystem", a, b)
	}
	if FreeBytes(filepath.Join(a, "not", "there")) <= 0 {
		t.Error("no free bytes known")
	}
	from := filepath.Join(a, "from")
	os.Mkdir(from, 0o755)
	empty := filepath.Join(b, "empty")
	os.Mkdir(empty, 0o755)
	if err := renameNoReplace(from, empty); err == nil {
		t.Error("an empty dir replaced")
	}
	to := filepath.Join(b, "to")
	if err := renameNoReplace(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); err != nil {
		t.Error(err)
	}
}
