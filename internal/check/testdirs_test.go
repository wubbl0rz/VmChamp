package check

import (
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// TestMain keeps the tests out of the user's cache and runtime dirs
// (~/.cache/vmchamp, ~/Library/Caches/vmchamp and vmchamp-run on macOS): a
// test that wants another one sets its own.
func TestMain(m *testing.M) {
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	// A child of a test (a re-exec under confinement) has them from its
	// parent already, and may make no dir.
	if os.Getenv(isolatedEnv) == "1" {
		return m.Run()
	}
	tmp, err := os.MkdirTemp("", "vmchamp-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)
	if os.Getenv("VMCHAMP_DIR") == "" {
		os.Setenv("XDG_CACHE_HOME", tmp+"/cache")
	}
	if os.Getenv(engine.TestUserRunEnv) == "" {
		os.Setenv(engine.TestUserRunEnv, tmp+"/run")
	}
	os.Setenv(isolatedEnv, "1")
	return m.Run()
}

// isolatedEnv tells a child of a test that its dirs are set.
const isolatedEnv = "VMCHAMP_TEST_ISOLATED"
