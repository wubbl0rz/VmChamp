package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The guest binary dir is a read-only copy named by hash; a new binary gets a new dir,
// the old one goes once no runtime dir names it.
func TestEnsureGuestBin(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", sockDir(t))
	exe := filepath.Join(t.TempDir(), "vmchamp")
	os.WriteFile(exe, []byte("one"), 0o755)
	old := guestBinExe
	guestBinExe = func(string) (string, error) { return exe, nil }
	defer func() { guestBinExe = old }()

	runA, err := vmRuntimeDir("a")
	if err != nil {
		t.Fatal(err)
	}
	dirA, err := ensureGuestBin(context.Background(), runA, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dirA, "vmchamp"))
	if err != nil || string(b) != "one" {
		t.Fatalf("binary %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dirA, "vmchamp")); fi.Mode().Perm() != 0o555 {
		t.Errorf("binary mode %v", fi.Mode())
	}
	if ref, _ := os.ReadFile(filepath.Join(runA, guestBinRef)); strings.TrimSpace(string(ref)) != dirA {
		t.Errorf("ref %q", ref)
	}
	if entries, _ := os.ReadDir(dirA); len(entries) != 1 {
		t.Errorf("more than the binary in %s: %v", dirA, entries)
	}
	// Again: the same dir.
	if again, err := ensureGuestBin(context.Background(), runA, ""); err != nil || again != dirA {
		t.Errorf("again: %s %v", again, err)
	}

	// A new binary, machine a still running: both stay.
	os.WriteFile(exe, []byte("two"), 0o755)
	runB, _ := vmRuntimeDir("b")
	dirB, err := ensureGuestBin(context.Background(), runB, "")
	if err != nil || dirB == dirA {
		t.Fatalf("new binary: %s %v", dirB, err)
	}
	if _, err := os.Stat(dirA); err != nil {
		t.Errorf("a's dir pruned while a runs: %v", err)
	}
	// a stopped (its runtime dir gone): its dir goes at the next boot.
	vmCleanup(runA)
	if _, err := ensureGuestBin(context.Background(), runB, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirA); !os.IsNotExist(err) {
		t.Errorf("a's dir kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "vmchamp")); err != nil {
		t.Error(err)
	}
}

func TestBalloonGuestMem(t *testing.T) {
	st := balloonStats{LastUpdate: 1, Stats: map[string]int64{
		"stat-total-memory": 8 << 30, "stat-free-memory": 6 << 30, "stat-disk-caches": 1 << 30, "stat-swap-in": -1}}
	g := st.guestMem()
	if g == nil || g.UsedBytes != 1<<30 || g.CacheBytes != 1<<30 {
		t.Errorf("%+v", g)
	}
	st.LastUpdate = 0
	if st.guestMem() != nil {
		t.Error("stats before the first update")
	}
	st.LastUpdate, st.Stats["stat-disk-caches"] = 1, -1
	if st.guestMem() != nil {
		t.Error("stats without the cache")
	}
}

// A guest asked for its memory may answer anything.
func TestParseMeminfo(t *testing.T) {
	g, err := parseMeminfo("MemTotal:  4000 kB\nMemFree: 1000 kB\nMemAvailable: 3000 kB\nBuffers: 100 kB\nCached: 800 kB\nSwapCached: 100 kB\n")
	if err != nil || *g != (GuestMem{UsedBytes: 2000 << 10, CacheBytes: 1000 << 10}) {
		t.Errorf("%+v %v", g, err)
	}
	for _, s := range []string{"", "MemTotal: x kB\n", "MemTotal: 10 kB\nMemFree: 11 kB\n", "MemTotal: -5 kB\n", "MemTotal: 10 kB\nMemFree: -9 kB\nCached: 9223372036854775807 kB\nBuffers: 99 kB\n"} {
		if g, err := parseMeminfo(s); err == nil {
			t.Errorf("%q: %+v", s, g)
		}
	}
}
