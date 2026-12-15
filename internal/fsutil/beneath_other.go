//go:build !linux

package fsutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// openBeneath opens rel below dir for reading, refusing a symlink in any
// part of rel (ErrSymlinkOnPath). Not Linux: each part is looked at
// (Lstat) before the open, which leaves a window the Linux one (openat2,
// O_NOFOLLOW per part) has not; the last part is opened with O_NOFOLLOW.
func openBeneath(dir, rel string) (*os.File, error) {
	name := filepath.Join(dir, rel)
	cur := dir
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 || i < len(parts)-1 && !fi.IsDir() {
			return nil, fmt.Errorf("%s: %w: %s", name, ErrSymlinkOnPath, cur)
		}
	}
	return os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

// ownerOf is the uid of the file fi was taken from.
func ownerOf(fi fs.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
