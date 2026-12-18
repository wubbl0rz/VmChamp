package settings

import (
	"os"
	"testing"
)

// TestMain makes backend vm parse whatever this host has: tests that
// want it refused set canVM themselves.
func TestMain(m *testing.M) {
	canVM = func() bool { return true }
	noGPU = func() string { return "" }
	os.Exit(m.Run())
}
