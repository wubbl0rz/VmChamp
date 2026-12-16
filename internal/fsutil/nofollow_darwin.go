package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// OpenDirNoFollow opens the directory path (absolute, clean), refusing a
// symlink in any of its parts (ErrSymlinkOnPath): O_NOFOLLOW_ANY (macOS
// 11+), so there is no window between a look and the open. What it opens
// is what the path named at that moment, held. macOS's own links in /
// (systemLinks) are no one's to change and are followed.
func OpenDirNoFollow(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%s: want an absolute, clean path", path)
	}
	real := systemPath(path)
	fd, err := unix.Open(real, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW_ANY|unix.O_CLOEXEC, 0)
	if err == nil {
		return os.NewFile(uintptr(fd), path), nil
	}
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		return nil, symlinkError(path, firstNotDir(real), err)
	}
	return nil, &os.PathError{Op: "open", Path: path, Err: err}
}

// systemLinks are macOS's links in / into /private, root's on the sealed
// system volume: no user can point them elsewhere.
var systemLinks = []string{"/tmp", "/var", "/etc"}

// systemPath is path with one of systemLinks at its start resolved.
func systemPath(path string) string {
	for _, l := range systemLinks {
		if path == l || strings.HasPrefix(path, l+"/") {
			return "/private" + path
		}
	}
	return path
}

// firstNotDir is the first part of path that is a symlink or no directory,
// for the error message; path if none is (any more).
func firstNotDir(path string) string {
	cur := "/"
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && !fi.IsDir() {
			return cur
		}
	}
	return path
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
