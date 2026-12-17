//go:build !builderlive

package engine

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/testguard"
)

// TestMain fails the run when a test wrote into the user's vmchamp dirs.
func TestMain(m *testing.M) { testguard.Main(m) }
