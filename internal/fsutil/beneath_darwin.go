package fsutil

import (
	"os"

	"golang.org/x/sys/unix"
)

// openBeneath opens rel below dir for reading without following a symlink
// in any part of rel and without leaving dir: one openat(O_NOFOLLOW) per
// part, from the open dir (macOS has no openat2). O_NONBLOCK: a fifo there
// must not hold the open; what it is, is told from the opened file
// (ReadBeneath).
func openBeneath(dir, rel string) (*os.File, error) {
	root, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	defer unix.Close(root)
	return openBeneathWalk(root, dir, rel)
}
