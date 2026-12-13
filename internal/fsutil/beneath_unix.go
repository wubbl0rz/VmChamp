//go:build linux || darwin

package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// openBeneathWalk is openBeneath one part at a time, from the open
// directory root (dir).
func openBeneathWalk(root int, dir, rel string) (*os.File, error) {
	name := filepath.Join(dir, rel)
	parts := strings.Split(rel, "/")
	fd, own := root, false
	done := func() {
		if own {
			unix.Close(fd)
		}
	}
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= unix.O_NONBLOCK | unix.O_NOCTTY
		}
		next, err := unix.Openat(fd, part, flags, 0)
		done()
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return nil, fmt.Errorf("%s: %w: %v", name, ErrSymlinkOnPath, err)
		}
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: name, Err: err}
		}
		fd, own = next, true
	}
	return os.NewFile(uintptr(fd), name), nil
}

// ownerOf is the uid of the file fi was taken from.
func ownerOf(fi fs.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
