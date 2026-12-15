package fsutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotPlainFile is ReadBeneath's refusal of what is no regular file of
// the user, or is too big.
var ErrNotPlainFile = errors.New("not a regular file of the user within the size")

// ReadBeneath reads the file rel (relative, clean, no ..) below the
// directory dir, which someone else may write (a machine's home): no part
// of rel is followed if it is a symlink (ErrSymlinkOnPath), and the file
// must be a regular one that the user owns, of at most max bytes
// (ErrNotPlainFile), all told from the opened file, not from its name.
// mod is when it was last written. fs.ErrNotExist when a part of rel, or
// dir, is not there.
func ReadBeneath(dir, rel string, max int64) (data []byte, mod time.Time, err error) {
	if rel == "" || filepath.IsAbs(rel) || filepath.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, mod, fmt.Errorf("%s: want a clean path below %s", rel, dir)
	}
	f, err := openBeneath(dir, rel)
	if err != nil {
		return nil, mod, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, mod, err
	}
	name := filepath.Join(dir, rel)
	switch uid, ok := ownerOf(fi); {
	case !fi.Mode().IsRegular():
		return nil, mod, fmt.Errorf("%s: %w (%s)", name, ErrNotPlainFile, fi.Mode().Type())
	case !ok || uid != os.Getuid():
		return nil, mod, fmt.Errorf("%s: %w (not yours)", name, ErrNotPlainFile)
	case fi.Size() > max:
		return nil, mod, fmt.Errorf("%s: %w (%d bytes)", name, ErrNotPlainFile, fi.Size())
	}
	// The size may grow after the look: never more than max.
	data, err = io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, mod, err
	}
	if int64(len(data)) > max {
		clear(data)
		return nil, mod, fmt.Errorf("%s: %w (too big)", name, ErrNotPlainFile)
	}
	return data, fi.ModTime(), nil
}
