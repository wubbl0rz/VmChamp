//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// VMCHAMP_LIVE_CACHE keeps vmchamp's XDG_CACHE_HOME across runs: the
// builder image and data disk and the base disks with their record, so a
// rerun starts machines without building. A changed base recipe has another
// hash and is rebuilt. Machines and projects of earlier runs go (openCache).

// cacheDefault is the dir VMCHAMP_LIVE_CACHE=1 names, in VMCHAMP_LIVE_DIR;
// not vmchamp-live-*, which cleanStale treats as a run's root.
const cacheDefault = "vmchamp-cache-live"

// envCacheMax is the size in GiB above which a kept cache's builder data
// disk is removed at the start of a run (default cacheMaxGiB).
const (
	envCacheMax = "VMCHAMP_LIVE_CACHE_MAX"
	cacheMaxGiB = 30
)

// cacheDir is the cache dir of VMCHAMP_LIVE_CACHE: "" (none: in the
// root), "1" (cacheDefault in dir) or a path.
func cacheDir(v, dir string) (string, error) {
	switch {
	case v == "":
		return "", nil
	case v == "1":
		return filepath.Join(dir, cacheDefault), nil
	case !filepath.IsAbs(v):
		return "", fmt.Errorf("%s=%q: 1 or an absolute path", envCache, v)
	}
	return filepath.Clean(v), nil
}

// cacheLock is the kept cache's lock file, open while the run lasts.
var cacheLock *os.File

// freshCache: the kept cache is new or was emptied, so engine images and
// volumes with its label (runLabel) belong to an earlier cache; engineReady
// removes them on first use.
var freshCache bool

// openCache locks the kept cache for this run (one run at a time) and
// prunes machines and projects left by earlier runs, and the builder's data
// disk above VMCHAMP_LIVE_CACHE_MAX GiB (the base disks stay).
func openCache(dir string, maxGiB int) error {
	if _, err := os.Stat(filepath.Join(dir, ".suite.lock")); err != nil {
		freshCache = true
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".suite.lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return fmt.Errorf("%s: another run uses it", dir)
	}
	// Hold f, else its finalizer closes it at the next GC and drops the lock.
	cacheLock = f
	vm := filepath.Join(dir, "vmchamp", "vm")
	machines, _ := filepath.Glob(filepath.Join(vm, "machines", "vmchamp-*l*-*")) // vmName, with or without a setup ID
	projects := filepath.Join(dir, "vmchamp", "projects")
	if n := killUnder(append(slicesOf(machines, "/"), projects+"/")...); n > 0 {
		fmt.Printf("e2e: cache: killed %d processes of earlier runs\n", n)
	}
	for _, m := range machines {
		removeAll(m)
	}
	removeAll(projects)
	if len(machines) > 0 {
		fmt.Printf("e2e: cache: removed %d machines of earlier runs\n", len(machines))
	}
	if used := fileUsage(filepath.Join(vm, "vmchamp-builder", "data.raw")); used > int64(maxGiB)<<30 {
		if pruneBuilderData(dir) {
			fmt.Printf("e2e: cache: removed the builder's data disk (%d GiB, above %s=%d)\n", used>>30, envCacheMax, maxGiB)
		}
	}
	bases := baseDisks(dir)
	var size int64
	for name := range bases {
		for _, n := range []string{"root.raw", "root.qcow2", "vmlinuz", "initrd"} {
			size += fileUsage(filepath.Join(vm, "bases", name, n))
		}
	}
	fmt.Printf("e2e: cache %s: %d base disks (%d MiB), builder data %d MiB\n", dir, len(bases), size>>20,
		fileUsage(filepath.Join(vm, "vmchamp-builder", "data.raw"))>>20)
	return nil
}

// baseDisks are the base disks (and feature layers) in cache, by dir name.
func baseDisks(cache string) map[string]bool {
	bases := map[string]bool{}
	entries, _ := os.ReadDir(filepath.Join(cache, "vmchamp", "vm", "bases"))
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			bases[e.Name()] = true
		}
	}
	return bases
}

func slicesOf(paths []string, suffix string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p + suffix
	}
	return out
}

// fileUsage is what the file at path takes on disk (holes do not count).
func fileUsage(path string) int64 {
	var st syscall.Stat_t
	if syscall.Stat(path, &st) != nil {
		return 0
	}
	return st.Blocks * 512
}

// pruneBuilderData removes the builder's data disk in cache only while no
// vmchamp uses the builder (its lock, held shared by builds, taken
// exclusive, and no process left). It tells whether it did.
func pruneBuilderData(cache string) bool {
	lock := filepath.Join(cache, "vmchamp", "engine-qbuilder.lock")
	f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	b := filepath.Join(cache, "vmchamp", "vm", "vmchamp-builder")
	if pids := procsUnder([]string{b + "/"}, ancestors()); len(pids) > 0 {
		return false
	}
	return os.Remove(filepath.Join(b, "data.raw")) == nil
}
