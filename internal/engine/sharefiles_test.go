package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// wantShareFiles is the end of a command line: the limit, where there is one.
func wantShareFiles() string {
	if n := shareFiles(); n > 0 {
		return " " + plan.CmdlineShareFiles + "=" + strconv.FormatUint(n, 10)
	}
	return ""
}

// Only a share whose virtiofsd said that it is out of open files is full.
func TestFullShares(t *testing.T) {
	run := t.TempDir()
	log := func(tag, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(run, "virtiofsd-"+tag+".log"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := newVMState(testUp())
	const ok = "[2026-12-29T10:03:52Z INFO  virtiofsd] Client connected, servicing requests\n"
	log("vmchamp", ok)
	log("vol0", ok)
	if got := s.fullShares(run); got != nil {
		t.Errorf("none is full (vol1 has no log): %q", got)
	}
	log("vol1", ok+"[2026-12-29T10:04:26Z ERROR virtiofsd::passthrough::guest_fd_limit] No more file descriptors available to the guest (0 available out of 3390 initially), consider increasing the --rlimit-nofile value\n")
	if got := s.fullShares(run); !slices.Equal(got, []string{"/home/max"}) {
		t.Errorf("full: %q", got)
	}
}
