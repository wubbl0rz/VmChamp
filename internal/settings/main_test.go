package settings

import (
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/testguard"
)

// TestMain makes backend vm parse whatever this host has, as on Linux:
// tests that want it refused set canVM themselves. It fails the run when
// a test wrote into the user's vmchamp dirs.
func TestMain(m *testing.M) {
	canVM = func() bool { return true }
	noGPU = func() string { return "" }
	engine.SwapQEMU()
	os.Exit(testguard.New(testguard.UserDirs()).Run(m, os.Stderr))
}
