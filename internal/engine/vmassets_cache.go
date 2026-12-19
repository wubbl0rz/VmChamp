package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// Versions of the embedded bundle in the user cache (vmAssetsBase):
//
//   - base/<id>/: an extracted bundle (bundleDir), base/<id>.lock its lock;
//   - base/.lock: held to add or remove a version;
//   - base/.tmp-*: an extraction or removal in progress or crashed.
//
// Two vmchamp builds may use different versions at once (after an update,
// or side by side), so a version is removed only when unused: no run holds
// its lock shared (useVMAssets), and no process (qemu, virtiofsd,
// vhost-device-vsock, vsockd) runs from or names it in /proc. pruneVMAssets
// checks both under base/.lock, on every vm start and on rm.

// vmAssetsLock guards adding and removing versions in base.
const vmAssetsLock = ".lock"

// useVMAssets extracts bundle to bundleDir(base, bundle) if missing and
// prunes unused versions. It returns the dir and the release of its
// shared lock, which keeps other runs from removing it.
func useVMAssets(base string, bundle []byte) (dir string, release func(), err error) {
	return useVersion(base, filepath.Base(bundleDir(base, bundle)), func(tmp string) error {
		if err := untarXZ(tmp, bundle); err != nil {
			return err
		}
		return checkSums(tmp)
	})
}

// useVersion is useVMAssets for version id (isHexID), which fill makes in
// an empty dir.
func useVersion(base, id string, fill func(tmp string) error) (dir string, release func(), err error) {
	dir = filepath.Join(base, id)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", nil, fmt.Errorf("vm assets: %w", err)
	}
	release, err = lockVersion(base, id)
	if err != nil {
		return "", nil, fmt.Errorf("vm assets: %w", err)
	}
	if isDir(dir) {
		// If another run holds base/.lock, it prunes instead.
		if unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock)); ok {
			pruneVMAssets(base, append(ownBundles(base), id)...)
			unlock()
		}
		return dir, release, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	unlock, err := LockFile(ctx, filepath.Join(base, vmAssetsLock), nil)
	if err != nil {
		release()
		return "", nil, fmt.Errorf("vm assets: %w", err)
	}
	defer unlock()
	if !isDir(dir) {
		if err := makeVersion(base, dir, fill); err != nil {
			release()
			if unlock, ok := tryLockVersion(base, id); ok { // nobody waits for it
				os.Remove(filepath.Join(base, id+".lock"))
				unlock()
			}
			return "", nil, fmt.Errorf("vm assets: %w", err)
		}
	}
	pruneVMAssets(base, id)
	return dir, release, nil
}

// makeVersion has fill make a version in a temp dir and renames it to dir.
// The caller holds base/.lock.
func makeVersion(base, dir string, fill func(tmp string) error) error {
	tmp, err := os.MkdirTemp(base, ".tmp-")
	if err != nil {
		return err
	}
	err = fill(tmp)
	if err == nil {
		err = os.Chmod(tmp, 0o755)
	}
	if err == nil {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		os.RemoveAll(tmp)
	}
	return err
}

// PruneVMAssets removes unused bundle versions other than this build's,
// and leftovers. If another run holds base/.lock it does nothing, as that
// run prunes. Returns versions removed and bytes freed.
func PruneVMAssets() (n int, freed int64) {
	base, err := vmAssetsBase()
	if err != nil || !isDir(base) {
		return 0, 0
	}
	unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock))
	if !ok {
		return 0, 0
	}
	defer unlock()
	return pruneVMAssets(base, ownBundles(base)...)
}

// ownBundles are the version ids of this build's bundles in base: the
// main one and the emulator's (emulate.go).
func ownBundles(base string) []string {
	var ids []string
	for _, b := range [][]byte{vmAssets, tcgAssets} {
		if b != nil {
			ids = append(ids, filepath.Base(bundleDir(base, b)))
		}
	}
	return ids
}

// pruneVMAssets removes unused versions but those of keep, their locks, and
// everything else but base/.lock (crash leftovers: the caller holds
// base/.lock, so nothing is in progress). Returns versions and bytes.
func pruneVMAssets(base string, keep ...string) (n int, freed int64) {
	ents, err := os.ReadDir(base)
	if err != nil {
		return 0, 0
	}
	var ids []string // versions and lock files of versions
	seen := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		id := strings.TrimSuffix(name, ".lock")
		switch {
		case name == vmAssetsLock || slices.Contains(keep, id):
		case isHexID(id) && (id != name || e.IsDir()):
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		default:
			p := filepath.Join(base, name)
			size := treeUsage(p)
			if os.RemoveAll(p) == nil {
				freed += size
			}
		}
	}
	if len(ids) == 0 {
		return 0, freed
	}
	// Lock first, then check /proc: a run that has since ended leaves
	// only helpers, which /proc shows.
	var held []string
	var unlocks []func()
	defer func() {
		for _, u := range unlocks {
			u()
		}
	}()
	for _, id := range ids {
		if unlock, ok := tryLockVersion(base, id); ok {
			unlocks = append(unlocks, unlock)
			held = append(held, id)
		}
	}
	if len(held) == 0 {
		return 0, freed
	}
	used, err := vmAssetsUsed(base)
	if err != nil {
		return 0, freed
	}
	for _, id := range held {
		if used[id] {
			continue
		}
		dir := filepath.Join(base, id)
		if isDir(dir) {
			size := treeUsage(dir)
			// Rename first so a crash leaves a temp dir, not a partial version.
			tmp, err := os.MkdirTemp(base, ".tmp-")
			if err != nil {
				continue
			}
			if err := unix.Rename(dir, tmp); err != nil { // over the empty tmp
				os.Remove(tmp)
				continue
			}
			os.RemoveAll(tmp)
			n, freed = n+1, freed+size
		}
		// Removed while held: lockVersion notices and takes a new file.
		os.Remove(filepath.Join(base, id+".lock"))
	}
	return n, freed
}

// isHexID reports whether name is 12 lower hex digits: a bundle id or a
// BuilderRev.
func isHexID(name string) bool {
	if len(name) != 12 {
		return false
	}
	for _, c := range name {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Version locks are raw fds, not *os.File: a run holds its lock without a
// reference until it ends (embeddedTools), and a finalizer would release it.

// lockVersion takes version id's lock shared and returns the release.
func lockVersion(base, id string) (release func(), err error) {
	path := filepath.Join(base, id+".lock")
	for {
		fd, err := openLock(path)
		if err != nil {
			return nil, err
		}
		if err := flock(fd, unix.LOCK_SH); err != nil {
			unix.Close(fd)
			return nil, &os.PathError{Op: "flock", Path: path, Err: err}
		}
		if lockIsFile(fd, path) {
			return func() { unix.Close(fd) }, nil
		}
		unix.Close(fd) // removed by a prune meanwhile: the new one
	}
}

// tryLockVersion takes version id's lock exclusive if it is free.
func tryLockVersion(base, id string) (release func(), ok bool) {
	path := filepath.Join(base, id+".lock")
	fd, err := openLock(path)
	if err != nil {
		return nil, false
	}
	if flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil || !lockIsFile(fd, path) {
		unix.Close(fd)
		return nil, false
	}
	return func() { unix.Close(fd) }, true
}

// tryFlock flocks path exclusive if it is free.
func tryFlock(path string) (unlock func(), ok bool) {
	fd, err := openLock(path)
	if err != nil {
		return nil, false
	}
	if flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		unix.Close(fd)
		return nil, false
	}
	return func() { unix.Close(fd) }, true
}

// openLock opens or creates path close-on-exec, so helpers do not keep
// the lock.
func openLock(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return fd, nil
}

func flock(fd, how int) error {
	for {
		err := unix.Flock(fd, how)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// lockIsFile reports whether fd is still the file at path.
func lockIsFile(fd int, path string) bool {
	var a, b unix.Stat_t
	return unix.Fstat(fd, &a) == nil && unix.Stat(path, &b) == nil && a.Dev == b.Dev && a.Ino == b.Ino
}

// vmAssetsUsed are the versions some visible process runs from or names
// in an argument. Any process counts, as helper binaries may be renamed;
// a false positive only keeps a version longer.
func vmAssetsUsed(base string) (map[string]bool, error) {
	prefixes := []string{base + "/"}
	if real, err := filepath.EvalSymlinks(base); err == nil && real != base {
		prefixes = append(prefixes, real+"/") // the kernel's path of an exe is resolved
	}
	used := map[string]bool{}
	note := func(s string) {
		for _, p := range prefixes {
			for rest := s; ; {
				i := strings.Index(rest, p)
				if i < 0 {
					break
				}
				rest = rest[i+len(p):]
				id, _, _ := strings.Cut(rest, "/")
				used[id] = true
			}
		}
	}
	if err := hostproc.Each(note); err != nil {
		return nil, err
	}
	return used, nil
}
