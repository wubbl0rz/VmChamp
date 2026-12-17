package usbd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The recorded macOS bundle (tools/vmassets-darwin) has a vmchamp-usbd built
// from this source: vmchamp and its USB helper must speak the same protocol.
// The sum is source-sum.sh usbd's.
func TestUSBDRecorded(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, g := range []string{
		"cmd/vmchamp-usbd/*.go", "internal/usbd/*.go", "internal/usbd/iokit/*.go", "internal/usbd/iokit/*.[hm]",
		"internal/usbd/libusb/*.go", "internal/usbd/libusb/*.[hc]", "internal/usbip/*.go", "internal/usb/*.go",
	} {
		m, err := filepath.Glob(filepath.Join(root, g))
		if err != nil || len(m) == 0 {
			t.Fatalf("%s: %d files, %v", g, len(m), err)
		}
		files = append(files, m...)
	}
	files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "_test.go") })
	rels := make([]string, len(files))
	for i, f := range files {
		rels[i], _ = filepath.Rel(root, f)
		rels[i] = filepath.ToSlash(rels[i])
	}
	slices.Sort(rels)
	h := sha256.New()
	for _, rel := range rels {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(h, "%s\n%s", rel, b)
	}
	want := "vmchamp-usbd source sha256:" + hex.EncodeToString(h.Sum(nil))
	rec, err := os.ReadFile(filepath.Join(root, "tools/vmassets-darwin/vmassets-darwin-arm64.versions"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(string(rec), "\n"), want) {
		t.Errorf("the recorded bundle is older than its source (%s): on a Mac, VMASSETS_BUILD=1 VMASSETS_UPDATE=1 ./build.sh", want)
	}
}
