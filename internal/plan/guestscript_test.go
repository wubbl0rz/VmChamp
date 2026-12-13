package plan

import (
	"runtime"
	"testing"
)

// guestScript skips a test that runs a script of the machine's here: it is
// for Linux (/proc, GNU sed and stat, util-linux).
func guestScript(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("a script of the machine's, for Linux")
	}
}
