//go:build vmassets

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestVMAssetsRecorded: the embedded bundle is the one
// tools/qemu-static/vmassets-<goarch>.sha256 records (build.sh writes it
// with VMASSETS_UPDATE=1; a rebuild must give the same, docs/dev/qemu-static.md).
func TestVMAssetsRecorded(t *testing.T) {
	name := "vmassets-" + runtime.GOARCH + ".tar.xz"
	b, err := os.ReadFile("../../tools/qemu-static/vmassets-" + runtime.GOARCH + ".sha256")
	if os.IsNotExist(err) {
		t.Skipf("no recorded sum for %s", runtime.GOARCH)
	}
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(b))
	if len(f) != 2 || f[1] != name {
		t.Fatalf("recorded: %q", b)
	}
	sum := sha256.Sum256(vmAssets)
	if got := hex.EncodeToString(sum[:]); got != f[0] {
		t.Fatalf("embedded %s is %s, recorded %s: take the bundle of tools/qemu-static/out/ (build.sh) or record the new one (VMASSETS_UPDATE=1)", name, got, f[0])
	}
}
