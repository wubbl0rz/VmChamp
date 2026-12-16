package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// RepairVMAssets: without a bundle it does nothing; a missing or damaged
// copy is extracted anew, a fine one too (Was ""); a version a run
// holds is only checked; a bundle that does not match its own sums is
// an error and leaves the copy as it was.
func TestRepairVMAssets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("VMCHAMP_DIR", "")
	old := vmAssets
	t.Cleanup(func() { vmAssets = old })
	ctx := context.Background()

	vmAssets = nil
	if r, err := RepairVMAssets(ctx); err != nil || r.Embedded || r.Replaced {
		t.Fatalf("no bundle: %+v %v", r, err)
	}

	vmAssets = fakeBundle(t, goodFiles("1.0"), nil)
	r, err := RepairVMAssets(ctx)
	if err != nil || !r.Embedded || !r.Replaced || r.Was != "missing" || r.InUse {
		t.Fatalf("missing: %+v %v", r, err)
	}
	if err := checkSums(r.Dir); err != nil {
		t.Fatalf("after: %v", err)
	}
	if r, err = RepairVMAssets(ctx); err != nil || !r.Replaced || r.Was != "" {
		t.Fatalf("fine: %+v %v", r, err)
	}

	qemu := filepath.Join(r.Dir, "qemu-system-x86_64")
	if err := os.WriteFile(qemu, []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err = RepairVMAssets(ctx); err != nil || !r.Replaced || r.Was == "" || r.Was == "missing" {
		t.Fatalf("damaged: %+v %v", r, err)
	}
	if b, _ := os.ReadFile(qemu); string(b) == "changed" {
		t.Fatal("damaged file not replaced")
	}

	// A run holds the version: only checked.
	base := filepath.Dir(r.Dir)
	release, err := lockVersion(base, filepath.Base(r.Dir))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(qemu, []byte("changed"), 0o755)
	if r, err = RepairVMAssets(ctx); err != nil || r.Replaced || !r.InUse || r.Was == "" {
		t.Fatalf("in use: %+v %v", r, err)
	}
	release()

	// A bundle not matching its sums: an error, the copy stays.
	files := goodFiles("2.0")
	sums := map[string]string{}
	for n := range files {
		sums[n] = "0000000000000000000000000000000000000000000000000000000000000000"
	}
	vmAssets = fakeBundle(t, files, sums)
	if _, err := RepairVMAssets(ctx); err == nil {
		t.Fatal("bad bundle: no error")
	}
	for _, e := range entries(t, base) {
		if len(e) > 5 && e[:5] == ".tmp-" {
			t.Errorf("temp dir left: %s", e)
		}
	}
}
