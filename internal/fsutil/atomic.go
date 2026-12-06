// Package fsutil writes files whole or not at all.
package fsutil

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
)

// WriteFile writes data to path as WriteFrom does.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	return WriteFrom(path, bytes.NewReader(data), mode)
}

// WriteFrom copies r to path, whole or not at all, also after a crash
// or power cut: into a temp file next to it (making the dir), synced to
// disk, renamed over path, and the dir synced. Whoever reads path sees
// the old file or the new one; on an error path is as it was and no
// temp file is left. Dirs it makes for a file only the user may read
// (mode without group and other bits) are 0700, else 0755.
func WriteFrom(path string, r io.Reader, mode os.FileMode) error {
	dir := filepath.Dir(path)
	dmode := os.FileMode(0o755)
	if mode&0o077 == 0 {
		dmode = 0o700
	}
	if err := os.MkdirAll(dir, dmode); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename, nothing there
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	// The rename itself on disk; not every filesystem syncs a dir.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
