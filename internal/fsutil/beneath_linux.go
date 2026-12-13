package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// openBeneath opens rel below dir for reading without following a symlink
// in any part of rel and without leaving dir: openat2 with RESOLVE_BENEATH
// and RESOLVE_NO_SYMLINKS where the kernel has it (5.6+), else one
// openat(O_NOFOLLOW) per part. O_NONBLOCK: a fifo there must not hold the
// open; what it is, is told from the opened file (ReadBeneath).
func openBeneath(dir, rel string) (*os.File, error) {
	root, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	defer unix.Close(root)
	name := filepath.Join(dir, rel)
	how := unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOCTTY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS}
	fd, err := unix.Openat2(root, rel, &how)
	switch {
	case err == nil:
		return os.NewFile(uintptr(fd), name), nil
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.EXDEV):
		return nil, fmt.Errorf("%s: %w: %v", name, ErrSymlinkOnPath, err)
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EPERM), errors.Is(err, unix.EINVAL):
		// No openat2 (or a seccomp filter refuses it): the walk.
		return openBeneathWalk(root, dir, rel)
	}
	return nil, &os.PathError{Op: "open", Path: name, Err: err}
}
