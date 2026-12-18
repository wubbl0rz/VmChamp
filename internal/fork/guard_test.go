package fork

import (
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/testguard"
)

// TestMain fails the run when a test wrote into the user's vmchamp dirs.
// With receiveChildEnv it is a receive on its own stdin and stdout instead
// (TestReceiveStdoutGone).
func TestMain(m *testing.M) {
	if dir := os.Getenv(receiveChildEnv); dir != "" {
		err := Receive(os.Stdin, os.Stdout, "test", func(*Manifest) (*Place, error) { return place(dir), nil })
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	testguard.Main(m)
}
