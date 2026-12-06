package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// OpenDirNoFollow opens the directory path (absolute, clean) without
// following a symlink in any of its parts: openat2 with
// RESOLVE_NO_SYMLINKS where the kernel has it (5.6+), else one
// openat(O_NOFOLLOW|O_DIRECTORY) per part from /. A symlink anywhere on
// the way is ErrSymlinkOnPath. What it opens is what the path named at
// that moment, held: a later swap of a part does not change it.
func OpenDirNoFollow(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%s: want an absolute, clean path", path)
	}
	how := unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &how)
	switch {
	case err == nil:
		return os.NewFile(uintptr(fd), path), nil
	case errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR):
		// Which part: the walk below names it.
	case errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EINVAL):
		// No openat2 (or a seccomp filter refuses it): the walk.
	default:
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return openWalk(path)
}

// openWalk is OpenDirNoFollow one part at a time.
func openWalk(path string) (*os.File, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: "/", Err: err}
	}
	cur := "/"
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			continue
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		cur = filepath.Join(cur, part)
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return nil, symlinkError(path, cur, err)
		}
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: cur, Err: err}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

// SameDir tells whether f and the directory at path (followed) are the
// same inode.
func SameDir(f *os.File, path string) (bool, error) {
	var a, b unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &a); err != nil {
		return false, err
	}
	if err := unix.Stat(path, &b); err != nil {
		return false, err
	}
	return a.Dev == b.Dev && a.Ino == b.Ino, nil
}

// openDirFallback is the walk without openat2 (tests).
var openDirFallback = openWalk
