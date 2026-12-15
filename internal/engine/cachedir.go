package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// CacheRoot is vmchamp's cache dir (project.CacheDir).
func CacheRoot() (string, error) { return project.CacheDir() }

// SecureCacheRoot makes CacheRoot 0700 and refuses one owned by someone else
// or still open to others: kernels, disks, locks and sockets in it must be
// the user's alone. main runs it before each command.
func SecureCacheRoot() error {
	dir, err := CacheRoot()
	if err != nil {
		return err
	}
	return secureDir(dir, os.Getuid())
}

func secureDir(dir string, uid int) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("the vmchamp cache dir %s is not a directory", dir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("the vmchamp cache dir %s: no owner known", dir)
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("the vmchamp cache dir %s belongs to uid %d, not to you (uid %d): not using it (remove it, or set VMCHAMP_DIR or XDG_CACHE_HOME to a dir of yours)", dir, st.Uid, uid)
	}
	if fi.Mode().Perm() == 0o700 {
		return nil
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("the vmchamp cache dir %s is writable by others (%o) and cannot be made private: %w", dir, fi.Mode().Perm(), err)
		}
		return nil // readable by others only: no worse than before
	}
	return nil
}
