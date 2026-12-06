package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// What status shows of the vm backend: read only, nothing is made or
// started.

// QBuilderInfo is the QEMU builder as the cache and runtime dir hold it.
type QBuilderInfo struct {
	Rev    string // BuilderRev
	Cached bool   // the image of Rev is in the cache
	// Old are the images of other revs, OldBytes what they take.
	Old      int
	OldBytes int64
	// Running: a builder runs, of RunningRev ("" if it did not say).
	Running    bool
	RunningRev string
	// DataSize is the data disk's size, DataUsed its blocks; 0 without.
	DataSize, DataUsed int64
}

// QBuilderStatus looks at the builder in the cache.
func QBuilderStatus() (QBuilderInfo, error) {
	_, dir, err := builderDir()
	if err != nil {
		return QBuilderInfo{}, err
	}
	i := qbuilderInfoIn(dir, BuilderRev())
	i.RunningRev, i.Running = qbuilderAlive()
	return i, nil
}

// qbuilderInfoIn is the cache part of QBuilderStatus, in dir.
func qbuilderInfoIn(dir, rev string) QBuilderInfo {
	i := QBuilderInfo{Rev: rev, Cached: builderImageIn(dir, rev).ready()}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() || e.Name() == rev {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, e.Name(), "root.raw")); err == nil {
			i.Old++
			i.OldBytes += diskUsage(filepath.Join(dir, e.Name()))
		}
	}
	var st unix.Stat_t
	if unix.Stat(filepath.Join(dir, "data.raw"), &st) == nil {
		i.DataSize, i.DataUsed = st.Size, st.Blocks*512
	}
	return i
}

// VMBaseDisks counts the base disks in VMBasesDir and what they take.
func VMBaseDisks() (n int, used int64) {
	dir, err := VMBasesDir()
	if err != nil {
		return 0, 0
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			n++
			used += diskUsage(filepath.Join(dir, e.Name()))
		}
	}
	return n, used
}

// treeUsage is what the files under dir take (their blocks: holes do not
// count), 0 without dir.
func treeUsage(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		var st unix.Stat_t
		if err == nil && unix.Lstat(p, &st) == nil {
			n += st.Blocks * 512
		}
		return nil
	})
	return n
}

// QBuilderUsage is what the builder's dir takes: its images, the data
// disk, the logs.
func QBuilderUsage() int64 {
	dir, err := qbuilderDir()
	if err != nil {
		return 0
	}
	return treeUsage(dir)
}

// vmDownloadDirs are the vm backend's caches of what it downloads or
// unpacks: the embedded qemu and the builder's kernel.
func vmDownloadDirs() ([]string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return nil, err
	}
	ours := cache
	return []string{filepath.Join(ours, "vmassets"), filepath.Join(ours, "vm", "kernel")}, nil
}

// RemoveVMDownloads removes vmDownloadDirs (rm --all) and returns what
// they took. All come back on demand. Of the embedded qemu, only the
// versions nothing uses go (pruneVMAssets): another vmchamp build may
// start a machine meanwhile.
func RemoveVMDownloads() (freed int64, err error) {
	dirs, err := vmDownloadDirs()
	if err != nil {
		return 0, err
	}
	if base, err := vmAssetsBase(); err == nil && isDir(base) {
		if unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock)); ok {
			_, freed = pruneVMAssets(base, "")
			unlock()
		}
	}
	for _, d := range dirs {
		if filepath.Base(d) == "vmassets" {
			continue
		}
		freed += treeUsage(d)
		if err := os.RemoveAll(d); err != nil {
			return freed, err
		}
	}
	return freed, nil
}

// NoVMsReason says what this host lacks for vm machines, as "no
// /dev/kvm"; "" if nothing is known to lack.
func NoVMsReason() string {
	return noVMsReason(kvmLack("/dev/kvm"), vmReady, DetectVMHost)
}

// kvmLack is what is wrong with the kvm device at path, "" for nothing.
func kvmLack(path string) string {
	if _, err := os.Stat(path); err != nil {
		return "no " + path
	}
	if unix.Access(path, unix.R_OK|unix.W_OK) != nil {
		return path + " is not writable for you"
	}
	return ""
}

// noVMsReason: kvm is kvmLack's; ready vmReady; host detects the vm
// backend's tools (VMTools: the embedded bundle's).
func noVMsReason(kvm string, ready bool, host func() VMHost) string {
	if !ready {
		return "the vm backend runs on amd64 only so far, this is " + runtime.GOARCH + ": machines are containers here"
	}
	if kvm != "" {
		return kvm
	}
	h := host()
	if h.QEMU != "" && h.Virtiofsd != "" {
		return ""
	}
	if h.QEMU == "" && h.Virtiofsd == "" {
		return "this vmchamp has no QEMU and virtiofsd built in (build.sh embeds them)"
	}
	var why []string
	if h.QEMU == "" {
		why = append(why, "no QEMU")
	}
	if h.Virtiofsd == "" {
		why = append(why, "no virtiofsd")
	}
	return strings.Join(why, ", ")
}
