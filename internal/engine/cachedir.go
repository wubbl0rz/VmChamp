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

// CacheRoot is vmchamp's cache dir (project.CacheDir: ~/.cache/vmchamp,
// or $VMCHAMP_DIR/cache). All of vmchamp's cached files are under it.
func CacheRoot() (string, error) { return project.CacheDir() }

// SecureCacheRoot makes CacheRoot only the user's: a missing one is made
// 0700 (and the cache dir above it, if missing too), one of the user's
// with more permissions is made 0700. One that is not the user's, or that
// stays open to others, is refused: what is in it (kernels, disks, locks,
// sockets) would not be the user's alone. main runs it before a command.
func SecureCacheRoot() error {
	dir, err := CacheRoot()
	if err != nil {
		return err
	}
	return secureDir(dir, os.Getuid())
}

// secureDir is SecureCacheRoot on dir, for the user uid.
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
		return fmt.Errorf("vmchamp's cache dir %s is not a directory", dir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("vmchamp's cache dir %s: no owner known", dir)
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("vmchamp's cache dir %s belongs to uid %d, not to you (uid %d): not using it (remove it, or set VMCHAMP_DIR or XDG_CACHE_HOME to a dir of yours)", dir, st.Uid, uid)
	}
	if fi.Mode().Perm() == 0o700 {
		return nil
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		if fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("vmchamp's cache dir %s is writable by others (%o) and cannot be made private: %w", dir, fi.Mode().Perm(), err)
		}
		return nil // readable by others only: no worse than before
	}
	return nil
}
