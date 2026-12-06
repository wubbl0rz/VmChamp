package fsutil

import (
	"errors"
	"fmt"
)

// ErrSymlinkOnPath is OpenDirNoFollow's refusal: a part of the path is a
// symlink (or the path is no directory).
var ErrSymlinkOnPath = errors.New("a symlink on the way")

// symlinkError is OpenDirNoFollow's error for path, part being the
// symlink (or the first part it could not open as a directory).
func symlinkError(path, part string, err error) error {
	return fmt.Errorf("%s: %s is a symlink or no directory (%w: %v)", path, part, ErrSymlinkOnPath, err)
}
