package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// A vm process holds an exclusive flock on each disk image it writes, for
// as long as it runs: krunHV.start takes the locks and hands the files to
// the vm process, so there is no moment without one. The lock goes with
// the last process that has the file open: a crashed vm leaves none.
// libkrun locks nothing itself; QEMU has its own lock (OFD, which flock
// does not see), so on Linux this only keeps vmchamp's own writers apart.

// diskBusyError: another vm process holds the lock of Path.
type diskBusyError struct{ Path string }

func (e *diskBusyError) Error() string {
	return fmt.Sprintf("already running in another vm process: its disk %s is locked", filepath.Base(e.Path))
}

// lockDisk takes the lock of the disk image path without waiting; a
// *diskBusyError if a vm process holds it. Closing the file releases it,
// unless a child has a copy (exec.Cmd.ExtraFiles).
func lockDisk(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, &diskBusyError{Path: path}
		}
		return nil, &os.PathError{Op: "flock", Path: path, Err: err}
	}
	return f, nil
}

// lockDisks locks every path (lockDisk), all or none.
func lockDisks(paths []string) ([]*os.File, error) {
	var fs []*os.File
	for _, p := range paths {
		f, err := lockDisk(p)
		if err != nil {
			closeAll(fs)
			return nil, err
		}
		fs = append(fs, f)
	}
	return fs, nil
}

func closeAll(fs []*os.File) {
	for _, f := range fs {
		f.Close()
	}
}

// diskFree tells whether no vm process holds the lock of path; a missing
// file is free.
func diskFree(path string) error {
	f, err := lockDisk(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}
