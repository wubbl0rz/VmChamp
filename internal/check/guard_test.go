package check

import (
	"context"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/testguard"
)

// TestMain fails the run when a test wrote into the user's vmchamp dirs.
func TestMain(m *testing.M) {
	// Not the host's own engines (TestStoppedItems sets its own).
	engineChoices = func(context.Context) []engine.Candidate { return nil }
	testguard.Main(m)
}
