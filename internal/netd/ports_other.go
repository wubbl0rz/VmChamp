//go:build !linux

package netd

import (
	"errors"

	"golang.org/x/sys/unix"
)

// claimLock takes the claim's lock on fd: flock, as there are no open
// file description locks here (also per open file, dropped when the
// process ends); EAGAIN (EWOULDBLOCK) if another holds it.
func claimLock(fd int) error {
	return unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
}

// claimHeld tests for a claim's lock on fd. flock has no test: it takes
// a shared lock for a moment, so a Claim at that very moment fails.
func claimHeld(fd int) (bool, error) {
	err := unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	unix.Flock(fd, unix.LOCK_UN)
	return false, nil
}
