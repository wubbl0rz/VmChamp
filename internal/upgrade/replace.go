package upgrade

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// BinaryLimit is the most a release's binary may be (with its QEMU it
// is some 60 MiB).
const BinaryLimit = 1 << 30

// NotWritableError is Install's error when path's directory takes no
// new file: nothing was changed.
type NotWritableError struct {
	Path string
	Err  error
}

func (e *NotWritableError) Error() string {
	return fmt.Sprintf("cannot replace %s: %s is not writable for you (%v)", e.Path, filepath.Dir(e.Path), unwrapPath(e.Err))
}

func (e *NotWritableError) Unwrap() error { return e.Err }

// SumError is Install's error when the binary is not what SHA256SUMS
// says: nothing was changed.
type SumError struct{ Name string }

func (e *SumError) Error() string {
	return e.Name + "'s sha256 is not the one SHA256SUMS has: the binary is not the signed one"
}

// Install replaces the file path by what open gives, whose sha256 must
// be sum (name: what it is, for errors): written to a new file beside
// it first (in the same directory, so that the rename is atomic), with
// path's mode, synced, then renamed over path. On any error path stays
// as it was and the new file is gone. The new file is made before open
// is called: a directory it cannot write to fails before a download.
func Install(path, name string, sum [32]byte, open func() (io.ReadCloser, error)) (err error) {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".vmchamp-upgrade-*")
	if err != nil {
		return &NotWritableError{Path: path, Err: err}
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	body, err := open()
	if err != nil {
		return err
	}
	defer body.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, BinaryLimit+1))
	if err != nil {
		return fmt.Errorf("downloading %s: %v", name, err)
	}
	if n > BinaryLimit {
		return fmt.Errorf("%s: larger than %d bytes", name, BinaryLimit)
	}
	if [32]byte(h.Sum(nil)) != sum {
		return &SumError{Name: name}
	}
	if err := f.Chmod(st.Mode().Perm()); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// The rename itself to disk: the directory's entry.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// unwrapPath is err without the path an *os.PathError repeats.
func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
