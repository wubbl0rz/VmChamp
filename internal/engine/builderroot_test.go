package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sparseTestFile writes data at each offset of a new file of size at path.
func sparseTestFile(t *testing.T, path string, size int64, data map[int64]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for off, s := range data {
		if _, err := f.WriteAt([]byte(s), off); err != nil {
			t.Fatal(err)
		}
	}
}

// The root's sum is the content's, holes or zeros alike, and sees a
// change anywhere.
func TestBuilderRootSum(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	data := map[int64]string{0: "boot", 3<<20 + 100: "etc", 40 << 20: "end"}
	sparse := filepath.Join(dir, "sparse.raw")
	sparseTestFile(t, sparse, 64<<20, data)
	// The same content with its zeros written out (a dense copy).
	dense := filepath.Join(dir, "dense.raw")
	b := make([]byte, 64<<20)
	for off, s := range data {
		copy(b[off:], s)
	}
	if err := os.WriteFile(dense, b, 0o644); err != nil {
		t.Fatal(err)
	}
	s1, err := builderRootSum(sparse)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := builderRootSum(dense)
	if err != nil {
		t.Fatal(err)
	}
	if s1 != s2 {
		t.Errorf("sparse %s, dense %s", s1, s2)
	}
	for name, change := range map[string]map[int64]string{
		"a byte":            {3<<20 + 101: "X"},
		"in a hole":         {20 << 20: "planted"},
		"in the last block": {64<<20 - 1: "z"},
	} {
		p := filepath.Join(dir, "changed.raw")
		sparseTestFile(t, p, 64<<20, data)
		f, _ := os.OpenFile(p, os.O_WRONLY, 0)
		for off, s := range change {
			f.WriteAt([]byte(s), off)
		}
		f.Close()
		if s, _ := builderRootSum(p); s == s1 {
			t.Errorf("%s: same sum", name)
		}
	}
	// A longer file of the same data is another disk.
	p := filepath.Join(dir, "longer.raw")
	sparseTestFile(t, p, 65<<20, data)
	if s, _ := builderRootSum(p); s == s1 {
		t.Error("longer: same sum")
	}
}

// A sealed root passes the check; written to (or made writable, or its
// sum file gone) it does not.
func TestCheckBuilderRoot(t *testing.T) {
	img := builderImageIn(t.TempDir(), "aaaaaaaaaaaa")
	d := filepath.Dir(img.Root)
	os.MkdirAll(d, 0o755)
	sparseTestFile(t, img.Root, 32<<20, map[int64]string{0: "root", 5 << 20: "etc"})
	os.WriteFile(img.Kernel, []byte("k"), 0o644)
	os.WriteFile(img.Initrd, []byte("i"), 0o644)
	if img.ready() {
		t.Error("ready without its sum")
	}
	if err := checkBuilderRoot(img); err == nil {
		t.Error("checked without its sum")
	}
	if err := sealBuilderRoot(d); err != nil {
		t.Fatal(err)
	}
	if !img.ready() {
		t.Error("not ready when sealed")
	}
	if fi, _ := os.Stat(img.Root); fi.Mode().Perm() != 0o444 {
		t.Errorf("root.raw %v, want read-only", fi.Mode())
	}
	if err := checkBuilderRoot(img); err != nil {
		t.Errorf("sealed: %v", err)
	}
	// What a boot on the root itself would have done.
	os.Chmod(img.Root, 0o644)
	if err := checkBuilderRoot(img); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("writable: %v", err)
	}
	f, _ := os.OpenFile(img.Root, os.O_WRONLY, 0)
	f.WriteAt([]byte("/etc/taint"), 7<<20)
	f.Close()
	os.Chmod(img.Root, 0o444)
	if err := checkBuilderRoot(img); err == nil || !strings.Contains(err.Error(), "sum") {
		t.Errorf("written to: %v", err)
	}
}

// Each boot gets an overlay of its own on the image's root (never one
// another boot has), of the root's size; dropBuilderOverlays removes them
// and nothing else of the builder's dir.
func TestBuilderOverlay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	img := builderImageIn(dir, "aaaaaaaaaaaa")
	os.MkdirAll(filepath.Dir(img.Root), 0o755)
	sparseTestFile(t, img.Root, 16<<30, map[int64]string{0: "root"})
	a, err := newBuilderOverlay(dir, img)
	if err != nil {
		t.Fatal(err)
	}
	b, err := newBuilderOverlay(dir, img)
	if err != nil {
		t.Fatal(err)
	}
	if a == b || filepath.Dir(a) != dir || !strings.HasPrefix(filepath.Base(a), builderOverlayPrefix) || filepath.Ext(a) != builderOverlayExt {
		t.Errorf("overlays %s, %s", a, b)
	}
	for _, p := range []string{a, b} {
		h, err := readQcow2(p)
		if err != nil {
			t.Fatal(err)
		}
		if h.Backing != img.Root || h.BackingFmt != FormatRaw || h.Size != 16<<30 {
			t.Errorf("%s: %+v", p, h)
		}
		if fi, _ := os.Stat(p); fi.Size() > 1<<20 {
			t.Errorf("%s: %d bytes, want a small file", p, fi.Size())
		}
	}
	keep := []string{"data.raw", "console.log", "netd.log", "aaaaaaaaaaaa", "aaaaaaaaaaaa.lock", "bootstrap.lock"}
	for _, k := range keep[:3] {
		os.WriteFile(filepath.Join(dir, k), nil, 0o600)
	}
	os.WriteFile(filepath.Join(dir, "aaaaaaaaaaaa.lock"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, "bootstrap.lock"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, builderOverlayPrefix+"0011223344556677"+builderOverlayExt+".tmp"), nil, 0o600)
	if err := dropBuilderOverlays(dir); err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	slices.Sort(left)
	slices.Sort(keep)
	if !slices.Equal(left, keep) {
		t.Errorf("left %q, want %q", left, keep)
	}
	if err := dropBuilderOverlays(filepath.Join(dir, "gone")); err != nil {
		t.Errorf("no dir: %v", err)
	}
}
