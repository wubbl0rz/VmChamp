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

// TestVMAssetsRecorded: the embedded bundle matches tools/qemu-static/vmassets-<goarch>.sha256
// (build.sh VMASSETS_UPDATE=1 writes it; see docs/dev/qemu-static.md), on
// macOS tools/vmassets-darwin/vmassets-darwin-<goarch>.sha256.
func TestVMAssetsRecorded(t *testing.T) {
	dir, base := "../../tools/qemu-static/", "vmassets-"+runtime.GOARCH
	if runtime.GOOS == "darwin" {
		dir, base = "../../tools/vmassets-darwin/", "vmassets-darwin-"+runtime.GOARCH
	}
	name := base + ".tar.xz"
	b, err := os.ReadFile(dir + base + ".sha256")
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
		t.Fatalf("embedded %s is %s, recorded %s: tools/vmassets.sh get (or ./build.sh) puts the recorded one there", name, got, f[0])
	}
}
