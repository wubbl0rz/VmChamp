package engine

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sparse writes a file of apparent size 64 MiB with only 4 KiB of data.
func sparse(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 4096), 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
}

// A vm machine's size is what its files take (blocks), not their apparent
// size; links are not followed and a hard link counts once.
func TestVMDiskUsage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := vmDir("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sparse(t, filepath.Join(dir, vmOverlayFile))
	big := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(big, make([]byte, 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(big, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, vmOverlayFile), filepath.Join(dir, "hard")); err != nil {
		t.Fatal(err)
	}
	n, err := VMBackend{}.DiskUsage(context.Background(), "app")
	if err != nil {
		t.Fatal(err)
	}
	if n <= 0 || n >= 1<<20 {
		t.Errorf("size %d, want the allocated blocks (> 0, < 1 MiB), not 64 MiB nor the linked 8 MiB", n)
	}
}

// Without the dir, or past the deadline, there is no size.
func TestTreeSizeErrors(t *testing.T) {
	if _, err := TreeSize(context.Background(), filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Error("a missing dir has a size")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TreeSize(ctx, dir); err == nil {
		t.Error("an ended walk has a size")
	}
	if _, err := MachineUsage(context.Background(), &Machine{Name: "x/y", Backend: BackendVM}); err == nil {
		t.Error("a bad machine name has a size")
	}
}

// DiskSizes of a vm is its own overlay (allocated, virtual size), not the
// base below it; a machine without an overlay has none.
func TestVMDiskSizes(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := vmDir("app")
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "root.raw")
	if err := os.WriteFile(base, make([]byte, 8<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CopyVMDisk(VMBaseFiles{Root: base, Format: FormatRaw, Kernel: base, Initrd: base}, dir, 30); err != nil {
		t.Fatal(err)
	}
	got := VMBackend{}.DiskSizes(context.Background(), []string{"app", "gone"})
	d, ok := got["app"]
	if !ok || d.Size != 30<<30 || d.Used <= 0 || d.Used >= 1<<20 {
		t.Errorf("app: %+v (ok %v), want the overlay: 30 GiB virtual, under 1 MiB used", d, ok)
	}
	if _, ok := got["gone"]; ok || len(got) != 1 {
		t.Errorf("sizes %v, want only app", got)
	}
}

// DiskSizes of containers is one list call with sizes, matched by the
// whole name (the engine's name filter matches parts too).
func TestContainerDiskSizes(t *testing.T) {
	var lists int
	var query string
	useDocker(t, engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		if engineMeta(w, r, dockerVersion, `{"ID":"ENG1","Name":"h"}`) {
			return
		}
		lists++
		query = r.URL.RawQuery
		io.WriteString(w, `[{"Id":"1","Names":["/vmchamp-app"],"SizeRw":5242880},{"Id":"2","Names":["/vmchamp-app2"],"SizeRw":7}]`)
	}))
	got := DockerBackend{}.DiskSizes(context.Background(), []string{"vmchamp-app"})
	if lists != 1 || got["vmchamp-app"] != (Disk{Used: 5 << 20}) || len(got) != 1 {
		t.Errorf("%d calls, sizes %v; want one call and only vmchamp-app's 5 MiB", lists, got)
	}
	if want := "size=1"; !strings.Contains(query, want) {
		t.Errorf("query %q, want %s", query, want)
	}
	if got := (DockerBackend{}).DiskSizes(context.Background(), nil); len(got) != 0 || lists != 1 {
		t.Errorf("no names: %v after %d calls, want nothing and no call", got, lists)
	}
}
