package tools

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPUViewRepeat builds and runs gpuview/repeat_test.c (which held keys
// vmchamp-gpuview repeats on VNC desktops) with the host's C compiler.
func TestGPUViewRepeat(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "repeat_test")
	if out, err := exec.Command(cc, "-std=c11", "-Wall", "-Werror", "-o", bin, "gpuview/repeat_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v\n%s", err, out)
	}
}
