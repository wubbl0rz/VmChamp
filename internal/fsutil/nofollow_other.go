//go:build !linux

package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// OpenDirNoFollow opens the directory path (absolute, clean), refusing a
// symlink in any of its parts (ErrSymlinkOnPath). Not Linux: each part
// is looked at (Lstat) before the open, which leaves a window the Linux
// one (openat2, O_NOFOLLOW per part) has not.
func OpenDirNoFollow(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%s: want an absolute, clean path", path)
	}
	cur := "/"
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return nil, symlinkError(path, cur, errors.New("not a directory"))
		}
	}
	return os.Open(path)
}

// SameDir tells whether f and the directory at path (followed) are the
// same file.
func SameDir(f *os.File, path string) (bool, error) {
	a, err := f.Stat()
	if err != nil {
		return false, err
	}
	b, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return os.SameFile(a, b), nil
}

// openDirFallback is OpenDirNoFollow (tests).
var openDirFallback = OpenDirNoFollow
