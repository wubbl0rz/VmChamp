package settings

import (
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// TestMain makes backend vm parse whatever this host has, as on Linux: tests that
// want it refused set canVM themselves.
func TestMain(m *testing.M) {
	canVM = func() bool { return true }
	engine.SwapQEMU()
	os.Exit(m.Run())
}
