package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

// extractVMAssets is useVMAssets for a run that has ended: its lock let go.
func extractVMAssets(base string, bundle []byte) (string, error) {
	dir, release, err := useVMAssets(base, bundle)
	if err == nil {
		release()
	}
	return dir, err
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// startProc starts name with args; stop ends it, at the latest when the test ends.
func startProc(t *testing.T, name string, args ...string) (stop func()) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop = sync.OnceFunc(func() { cmd.Process.Kill(); cmd.Wait() })
	t.Cleanup(stop)
	return stop
}

// waitUsed waits until /proc shows a process using version id (a child
// just started may still show the parent's exe and cmdline).
func waitUsed(t *testing.T, base, id string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if used, _ := vmAssetsUsed(base); used[id] {
			return
		}
	}
	t.Fatalf("%s: not seen in use", id)
}

// A version goes only when no run holds it and no process runs from it
// or names it; the version in use stays meanwhile.
func TestPruneVMAssetsInUse(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	base := filepath.Join(t.TempDir(), "vmassets")
	a := fakeBundle(t, goodFiles("1.0"), nil)
	b := fakeBundle(t, goodFiles("2.0"), nil)
	dirA, releaseA, err := useVMAssets(base, a)
	if err != nil {
		t.Fatal(err)
	}
	idA := filepath.Base(dirA)

	// A run of A (its lock held): B's extraction keeps A.
	dirB, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	if !isDir(dirA) || !isDir(dirB) {
		t.Fatalf("held: left %v", entries(t, base))
	}

	// The run ended, its helper runs from A: kept.
	releaseA()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	if runtime.GOOS == "darwin" {
		// macOS kills a copy of its own sleep: a copy of this test blocks.
		sleep, _ = os.Executable()
		t.Setenv(fakeSelfEnv, "1")
	}
	bin, _ := os.ReadFile(sleep)
	helper := filepath.Join(dirA, "helper")
	writeExe(t, helper, bin)
	helperCmd := exec.Command(helper, "60")
	if err := helperCmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopHelper := func() { helperCmd.Process.Kill(); helperCmd.Wait() }
	defer stopHelper()
	waitUsed(t, base, idA)
	if _, err := extractVMAssets(base, b); err != nil || !isDir(dirA) {
		t.Fatalf("exe in A: %v, left %v", err, entries(t, base))
	}

	// A helper that only names a file of A (vsockd --bin, qemu -L): kept.
	stopHelper()
	tail := startProc(t, "tail", "-f", filepath.Join(dirA, "VERSIONS"))
	waitUsed(t, base, idA)
	if n, _ := pruneUnder(t, base, filepath.Base(dirB)); n != 0 || !isDir(dirA) {
		t.Fatalf("argument in A: pruned %d, left %v", n, entries(t, base))
	}

	// Nothing uses A: it goes.
	tail()
	if n, _ := pruneUnder(t, base, filepath.Base(dirB)); n != 1 || isDir(dirA) {
		t.Fatalf("unused: pruned %d, left %v", n, entries(t, base))
	}
}

// pruneUnder is PruneVMAssets for base, keeping keep.
func pruneUnder(t *testing.T, base, keep string) (int, int64) {
	t.Helper()
	unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock))
	if !ok {
		t.Fatal("base locked")
	}
	defer unlock()
	return pruneVMAssets(base, keep)
}

// Unused, A goes with its lock file; B, kept, stays.
func TestPruneVMAssetsUnused(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	base := filepath.Join(t.TempDir(), "vmassets")
	dirA, err := extractVMAssets(base, fakeBundle(t, goodFiles("1.0"), nil))
	if err != nil {
		t.Fatal(err)
	}
	b := fakeBundle(t, goodFiles("2.0"), nil)
	dirB := bundleDir(base, b)
	// B's run is held up (base/.lock taken): A stays until B extracts.
	unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock))
	if !ok {
		t.Fatal("base locked")
	}
	done := make(chan error)
	go func() { _, err := extractVMAssets(base, b); done <- err }()
	time.Sleep(50 * time.Millisecond)
	if !isDir(dirA) {
		t.Fatal("A pruned without base/.lock")
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := []string{".lock", filepath.Base(dirB), filepath.Base(dirB) + ".lock"}
	if got := entries(t, base); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	// Nothing else: rm prunes B too, unless it is the build's own.
	if n, freed := pruneUnder(t, base, filepath.Base(dirB)); n != 0 || freed != 0 {
		t.Errorf("own pruned: %d %d", n, freed)
	}
	if n, freed := pruneUnder(t, base, ""); n != 1 || freed <= 0 || isDir(dirB) {
		t.Errorf("unused pruned: %d %d, left %v", n, freed, entries(t, base))
	}
}

// What a crash leaves (a half extraction or removal, a lock file of no
// version, junk) goes; a lock file of a version a run is about to
// extract stays.
func TestPruneVMAssetsLeftovers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	base := filepath.Join(t.TempDir(), "vmassets")
	os.MkdirAll(filepath.Join(base, ".tmp-123", "share"), 0o755)
	os.WriteFile(filepath.Join(base, ".tmp-123", "share", "x"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(base, "0123456789ab.lock"), nil, 0o644)
	os.WriteFile(filepath.Join(base, "abcdefabcdef"), []byte("not a dir"), 0o644)
	os.WriteFile(filepath.Join(base, "junk"), nil, 0o644)
	waiting, err := lockVersion(base, "fedcba987654") // a run waiting for base/.lock
	if err != nil {
		t.Fatal(err)
	}
	defer waiting()
	dir, err := extractVMAssets(base, fakeBundle(t, goodFiles("1.0"), nil))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".lock", filepath.Base(dir), filepath.Base(dir) + ".lock", "fedcba987654.lock"}
	if got := entries(t, base); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// A run that opened a version's lock file as a prune removed it takes the
// new one: never two holders of different files.
func TestLockVersionRemoved(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "0123456789ab.lock")
	unlock, ok := tryLockVersion(base, "0123456789ab")
	if !ok {
		t.Fatal("not locked")
	}
	got := make(chan func())
	go func() {
		release, err := lockVersion(base, "0123456789ab")
		if err != nil {
			t.Error(err)
		}
		got <- release
	}()
	time.Sleep(50 * time.Millisecond)
	os.Remove(path)
	unlock()
	release := <-got
	if release == nil {
		return
	}
	defer release()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("no new lock file: %v", err)
	}
	// The holder holds the file at path.
	if u, ok := tryLockVersion(base, "0123456789ab"); ok {
		u()
		t.Error("locked exclusive beside a shared holder")
	}
}

// Runs of two versions at once, each several times: both stay while
// held, the extracted ones are whole; when all ended, a prune keeps only
// the one it is told to.
func TestUseVMAssetsConcurrent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	base := filepath.Join(t.TempDir(), "vmassets")
	bundles := [][]byte{fakeBundle(t, goodFiles("1.0"), nil), fakeBundle(t, goodFiles("2.0"), nil)}
	var wg sync.WaitGroup
	releases := make([]func(), 12)
	errs := make([]error, 12)
	for i := range releases {
		wg.Go(func() {
			var dir string
			dir, releases[i], errs[i] = useVMAssets(base, bundles[i%2])
			if errs[i] == nil {
				errs[i] = checkSums(dir)
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	for _, b := range bundles {
		if !isDir(bundleDir(base, b)) {
			t.Fatalf("held version gone: left %v", entries(t, base))
		}
	}
	for _, r := range releases {
		r()
	}
	keep := filepath.Base(bundleDir(base, bundles[1]))
	if n, _ := pruneUnder(t, base, keep); n != 1 {
		t.Errorf("pruned %d, left %v", n, entries(t, base))
	}
	if want := []string{".lock", keep, keep + ".lock"}; !slices.Equal(entries(t, base), want) {
		t.Errorf("left %v, want %v", entries(t, base), want)
	}
}
