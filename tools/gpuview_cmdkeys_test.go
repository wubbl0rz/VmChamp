package tools

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPUViewCmdKeys builds and runs gpuview/cmdkeys_test.c (the Cmd keys
// of vmchamp-gpuview on macOS, gpuview/cmdkeys.h) with the host's C
// compiler.
func TestGPUViewCmdKeys(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "cmdkeys_test")
	if out, err := exec.Command(cc, "-std=c11", "-Wall", "-Werror", "-o", bin, "gpuview/cmdkeys_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v\n%s", err, out)
	}
}
