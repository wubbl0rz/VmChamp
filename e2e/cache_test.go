//go:build vmlive

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The cache knob (VMCHAMP_LIVE_CACHE): vmchamp's XDG_CACHE_HOME in a dir
// kept across runs instead of the run's root. What it keeps: the builder
// image and its data disk (dockerd's images), the base disks and their
// record. A rerun's start finds the base of its distro recorded with its
// disk and makes the machine from it: no builder, no build. A base whose
// recipe changed has another hash (plan.BaseDockerfile): no record, it is
// built and replaces the old one's record (its disk goes at the next rm,
// engine.PruneVMBases). The rest of the cache is the runs' own and goes:
// see openCache.

// cacheDefault is the dir VMCHAMP_LIVE_CACHE=1 names, in VMCHAMP_LIVE_DIR;
// not vmchamp-live-*: that is a run's root (cleanStale).
const cacheDefault = "vmchamp-cache-live"

// envCacheMax is the size in GiB above which a kept cache's builder data
// disk goes at the start of a run (default cacheMaxGiB).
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

// freshCache: the kept cache is new (or was emptied: rm -rf, as the
// weekly run does), so the images and volumes on Docker and Podman
// labeled with it (suite.runLabel) are an earlier cache's: the first
// use of an engine removes them (engineReady), and the run starts from
// nothing there too.
var freshCache bool

// openCache takes the kept cache for this run (one run at a time: an
// flock held until the process ends) and prunes it: what earlier runs
// left of their machines and projects (a run killed, say), and the
// builder's data disk once it takes more than VMCHAMP_LIVE_CACHE_MAX
// GiB (the next build pulls again; the base disks stay).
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
	// f stays open (and locked) until the process ends: held here, else
	// its finalizer closes it at the next GC and the lock is gone.
	cacheLock = f
	vm := filepath.Join(dir, "vmchamp", "vm")
	machines, _ := filepath.Glob(filepath.Join(vm, "machines", "vmchamp-l*-*")) // vmName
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
	if used := fileUsage(filepath.Join(vm, "builder", "data.raw")); used > int64(maxGiB)<<30 {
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
		fileUsage(filepath.Join(vm, "builder", "data.raw"))>>20)
	return nil
}

// baseDisks are the base disks (and feature layers) in the cache dir
// cache now, by dir name.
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

// pruneBuilderData removes the builder's data disk in the cache dir
// cache, only while no vmchamp uses the builder: its lock
// (engine-qbuilder.lock, which builds hold shared) taken exclusive, and
// no process of it left. It tells whether it did.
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
	b := filepath.Join(cache, "vmchamp", "vm", "builder")
	if pids := procsUnder([]string{b + "/"}, ancestors()); len(pids) > 0 {
		return false
	}
	return os.Remove(filepath.Join(b, "data.raw")) == nil
}
