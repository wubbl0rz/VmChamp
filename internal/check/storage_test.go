package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSized writes n bytes of data (not sparse) at path, making its dir.
func writeSized(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", n)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiskUsage(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeSized(t, filepath.Join(root, "a"), 64<<10)
	writeSized(t, filepath.Join(root, "sub", "b"), 64<<10)
	writeSized(t, filepath.Join(root, "skip", "c"), 1<<20)
	if err := os.Link(filepath.Join(root, "a"), filepath.Join(root, "sub", "a-link")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "big")
	writeSized(t, outside, 4<<20)
	os.Symlink(outside, filepath.Join(root, "to-big"))
	os.Symlink(filepath.Dir(outside), filepath.Join(root, "to-dir"))

	u := diskUsage(ctx, root, filepath.Join(root, "skip"))
	// a once (hard link), b, the dirs and symlinks themselves: not big, not c.
	if u.bytes < 128<<10 || u.bytes > 512<<10 || u.cut || u.missing || u.unreadable != 0 {
		t.Errorf("usage %+v", u)
	}
	if all := diskUsage(ctx, root); all.bytes < u.bytes+1<<20 {
		t.Errorf("skip not counted when not skipped: %+v", all)
	}

	if m := diskUsage(ctx, filepath.Join(root, "nope")); !m.missing || m.String() != "none" {
		t.Errorf("missing: %+v %q", m, m.String())
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for i := range 2000 {
		writeSized(t, filepath.Join(root, "many", strings.Repeat("f", 1+i%50)+string(rune('a'+i/50))), 1)
	}
	if c := diskUsage(cancelled, root); !c.cut || !strings.Contains(c.String(), "cut short") || !strings.HasPrefix(c.String(), "> ") {
		t.Errorf("cancelled: %+v %q", c, c.String())
	}

	if os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		writeSized(t, filepath.Join(locked, "x"), 1)
		os.Chmod(locked, 0)
		defer os.Chmod(locked, 0o755)
		if l := diskUsage(ctx, root); l.unreadable != 1 || !strings.Contains(l.String(), "1 unreadable") {
			t.Errorf("unreadable: %+v %q", l, l.String())
		}
	}
}

func TestFreeItem(t *testing.T) {
	for _, c := range []struct {
		free uint64
		want Status
	}{{20 << 30, OK}, {9 << 30, Warn}, {2 << 30, Fail}} {
		it := freeItem(c.free)
		if it.Status != c.want || (c.want != OK) != (it.Hint != "") {
			t.Errorf("freeItem(%d) = %+v", c.free, it)
		}
	}
}

func TestFreeItems(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	// Not there yet: its nearest parent counts. Same filesystem: one item.
	items := freeItems([]place{{"cache", filepath.Join(a, "not", "yet")}, {"homes", b}})
	if len(items) != 1 || items[0].Label != "free space" || !strings.HasSuffix(items[0].Detail, " free for cache and homes") {
		t.Errorf("items %+v", items)
	}
}

// fakeXDG points HOME and the XDG dirs into a temp dir and returns it.
func fakeXDG(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(h, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(h, ".local", "share"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	return h
}

// treePaths is every path under root, for checking that nothing was made.
func treePaths(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	filepath.Walk(root, func(p string, _ os.FileInfo, _ error) error {
		paths = append(paths, p)
		return nil
	})
	return paths
}

func TestStorageReadOnly(t *testing.T) {
	h := fakeXDG(t)
	writeSized(t, filepath.Join(h, ".local", "share", "vmchamp", "home", "app-0123abcd", "f"), 8<<10)
	writeSized(t, filepath.Join(h, ".cache", "vmchamp", "projects", "x.build.log"), 8<<10)
	before := treePaths(t, h)
	sec := Storage(&Env{Ctx: context.Background(), Home: h})
	if after := treePaths(t, h); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("Storage changed the tree:\nbefore %q\nafter  %q", before, after)
	}
	labels := map[string]Item{}
	for _, it := range sec.Items {
		labels[it.Label] = it
	}
	if len(sec.Items) != 2 || labels["free space"].Brief == "" {
		t.Errorf("items %+v", sec.Items)
	}
	// The home and a download, 8 KiB each, at least.
	if b := labels["total"].Brief; !strings.HasSuffix(b, " KiB") || strings.HasPrefix(b, "0 B") {
		t.Errorf("total: %q", b)
	}
}

// Storage: the vm backend's dirs count in the total once, and get a line
// of their own, the parts that are there.
func TestStorageVM(t *testing.T) {
	h := fakeXDG(t)
	ours := filepath.Join(h, ".cache", "vmchamp")
	writeSized(t, filepath.Join(ours, "vm", "vmchamp-builder", "abc", "root.raw"), 1<<20)
	writeSized(t, filepath.Join(ours, "vm", "bases", "d1", "root.raw"), 1<<20)
	writeSized(t, filepath.Join(ours, "vm", "machines", "app-0123abcd", "root.raw"), 1<<20)
	writeSized(t, filepath.Join(ours, "vmassets", "x", "qemu"), 1<<20)
	sec := Storage(&Env{Ctx: context.Background(), Home: h})
	labels := map[string]Item{}
	for _, it := range sec.Items {
		labels[it.Label] = it
	}
	vm := labels["vm backend"].Brief
	for _, w := range []string{"builder 1.0 MiB", "base disks 1.0 MiB", "machines 1.0 MiB", vmToolsPart + " 1.0 MiB"} {
		if !strings.Contains(vm, w) {
			t.Errorf("vm line %q lacks %q", vm, w)
		}
	}
	if strings.Contains(vm, "layers") || strings.Contains(vm, "kernels") {
		t.Errorf("vm line names parts that are not there: %q", vm)
	}
	// 4 MiB, each once: not 8.
	if b := labels["total"].Brief; !strings.HasPrefix(b, "4.") {
		t.Errorf("total: %q", b)
	}
	if _, ok := vmItem([]part{{"builder", usage{missing: true}}}); ok {
		t.Error("vm line without any part")
	}
}

func TestTilde(t *testing.T) {
	for _, c := range [][3]string{
		{"/h", "/h/.cache/vmchamp", "~/.cache/vmchamp"},
		{"/h", "/h", "/h"},
		{"/h", "/hx/y", "/hx/y"},
		{"", "/h/y", "/h/y"},
	} {
		if got := tilde(c[0], c[1]); got != c[2] {
			t.Errorf("tilde(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
