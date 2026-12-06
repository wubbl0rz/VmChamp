package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The versions of the embedded bundle in the user cache (vmAssetsBase):
//
//   - base/<id>/: a bundle, extracted (bundleDir);
//   - base/<id>.lock: its lock;
//   - base/.lock: the lock of base itself, held to add or remove a
//     version;
//   - base/.tmp-*: an extraction or removal under way, or left by a
//     crash.
//
// Two vmchamp builds may use different versions at once (one updated
// while machines of the other run, two builds side by side), so a
// version goes only when nothing uses it:
//
//   - a run that uses it holds its lock shared, from before it looks for
//     the dir until the run ends (useVMAssets);
//   - the helpers that run started (qemu, virtiofsd, vhost-device-vsock
//     and `vmchamp internal vsockd`, which starts vhost-device-vsock again) outlive
//     it: their exe or an argument (qemu's -L, vsockd's --bin) is in the
//     dir, as /proc says.
//
// pruneVMAssets removes a version under base/.lock with its lock held
// exclusive (so no run uses it, nor starts a helper from it) and no
// such process. It runs whenever a vm machine starts and on rm.

// vmAssetsLock is the lock of base itself.
const vmAssetsLock = ".lock"

// useVMAssets extracts bundle to bundleDir(base, bundle) if it is not
// there (into a temp dir, checked against its SHA256SUMS, then renamed,
// under base/.lock) and removes the versions nothing uses. It returns the
// dir and the release of its lock, held shared until then: no other run
// removes the version meanwhile.
func useVMAssets(base string, bundle []byte) (dir string, release func(), err error) {
	dir = bundleDir(base, bundle)
	id := filepath.Base(dir)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", nil, fmt.Errorf("vm assets: %w", err)
	}
	release, err = lockVersion(base, id)
	if err != nil {
		return "", nil, fmt.Errorf("vm assets: %w", err)
	}
	if isDir(dir) {
		// Another run may be extracting or pruning: it prunes then.
		if unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock)); ok {
			pruneVMAssets(base, id)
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
		if err := extractBundle(base, dir, bundle); err != nil {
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

// extractBundle extracts bundle into a temp dir in base, checks it
// against its SHA256SUMS and renames it to dir. The caller holds
// base/.lock.
func extractBundle(base, dir string, bundle []byte) error {
	tmp, err := os.MkdirTemp(base, ".tmp-")
	if err != nil {
		return err
	}
	err = untarXZ(tmp, bundle)
	if err == nil {
		err = checkSums(tmp)
	}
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

// PruneVMAssets removes the versions of the embedded bundle in the user
// cache that no machine and no other run uses, but this build's own, and
// leftovers of failed extractions. Another run adding or removing one
// meanwhile prunes itself: this one then does nothing. It returns how
// many versions it removed and how many bytes that freed.
func PruneVMAssets() (n int, freed int64) {
	base, err := vmAssetsBase()
	if err != nil || !isDir(base) {
		return 0, 0
	}
	keep := ""
	if vmAssets != nil {
		keep = filepath.Base(bundleDir(base, vmAssets))
	}
	unlock, ok := tryFlock(filepath.Join(base, vmAssetsLock))
	if !ok {
		return 0, 0
	}
	defer unlock()
	return pruneVMAssets(base, keep)
}

// pruneVMAssets removes the versions in base but keep that nothing uses
// (see above), their lock files, and anything else but base/.lock: temp
// dirs left by a crash, as every extraction and removal holds
// base/.lock, as the caller does. It returns how many versions it removed
// and how many bytes that freed.
func pruneVMAssets(base, keep string) (n int, freed int64) {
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
		case name == vmAssetsLock || id == keep:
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
	// Exclusive first: a run that held one shared and has ended since
	// left only helpers, which the look at /proc after this sees.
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
			// Renamed first: a crash in the middle leaves a temp dir,
			// not a version with files missing.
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
		// Gone with the lock still held: a run that opened the file
		// meanwhile sees it was removed and takes a new one.
		os.Remove(filepath.Join(base, id+".lock"))
	}
	return n, freed
}

// isHexID tells whether name is 12 lower hex digits: a version's id
// (bundleDir) or a BuilderRev.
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

// The version locks are raw fds, not *os.File: a run holds its own until
// it ends (embeddedTools) without keeping a reference, and a file's
// finalizer would let go of it.

// lockVersion takes the lock of version id in base shared, making its
// file if needed. It returns the release.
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

// tryLockVersion takes the lock of version id in base exclusive if
// nobody holds it. It returns the release.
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

// tryFlock takes the flock on the file at path, made if needed, if nobody
// holds it. It returns the unlock.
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

// openLock opens the lock file at path, made if needed, close-on-exec:
// a helper started does not keep the lock.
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

// lockIsFile tells whether the open lock file fd is still the one at
// path.
func lockIsFile(fd int, path string) bool {
	var a, b unix.Stat_t
	return unix.Fstat(fd, &a) == nil && unix.Stat(path, &b) == nil && a.Dev == b.Dev && a.Ino == b.Ino
}

// procDir is /proc; tests change it.
var procDir = "/proc"

// vmAssetsUsed is the ids of the versions in base that a process runs
// from (its exe) or names in an argument. Every process this user can
// see counts, whatever its name: a helper's binary may be renamed, a
// process that only names a path keeps a version longer, no harm.
func vmAssetsUsed(base string) (map[string]bool, error) {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return nil, err
	}
	prefixes := []string{base + "/"}
	if real, err := filepath.EvalSymlinks(base); err == nil && real != base {
		prefixes = append(prefixes, real+"/") // /proc/<pid>/exe is resolved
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
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		proc := filepath.Join(procDir, e.Name())
		if exe, err := os.Readlink(proc + "/exe"); err == nil {
			note(strings.TrimSuffix(exe, " (deleted)"))
		}
		// Also when exe is not for us (another gid: sg docker): argv[0]
		// is the path it was started by.
		if b, err := os.ReadFile(proc + "/cmdline"); err == nil {
			for a := range strings.SplitSeq(string(b), "\x00") {
				note(a)
			}
		}
	}
	return used, nil
}
