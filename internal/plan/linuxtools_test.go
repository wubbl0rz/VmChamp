package plan

import (
	"runtime"
	"testing"
)

// linuxTools skips a test that runs a guest script on the host: the
// scripts are for a Linux machine and need what it has.
func linuxTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("runs a guest script on the host: needs Linux (/proc, GNU sed and stat, bash 4, mountpoint)")
	}
}
