package tools

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPUViewBounds builds and runs gpuview/bounds_test.c (the checks of
// sizes and rects from a source in vmchamp-gpuview, gpuview/bounds.h) with
// the host's C compiler.
func TestGPUViewBounds(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "bounds_test")
	if out, err := exec.Command(cc, "-std=c11", "-Wall", "-Wextra", "-Werror", "-o", bin, "gpuview/bounds_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v\n%s", err, out)
	}
}
