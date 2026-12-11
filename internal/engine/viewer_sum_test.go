//go:build viewer

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestViewerRecorded: the embedded viewer bundle matches
// tools/viewer-static/viewer-<goarch>.sha256 (docs/dev/viewer-static.md).
func TestViewerRecorded(t *testing.T) {
	name := "viewer-" + runtime.GOARCH + ".tar.xz"
	b, err := os.ReadFile("../../tools/viewer-static/viewer-" + runtime.GOARCH + ".sha256")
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
	sum := sha256.Sum256(viewerBundle)
	if got := hex.EncodeToString(sum[:]); got != f[0] {
		t.Fatalf("embedded %s is %s, recorded %s: tools/vmassets.sh --viewer get (or ./build.sh) puts the recorded one there", name, got, f[0])
	}
}
