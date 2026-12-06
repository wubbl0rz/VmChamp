package netd

import "golang.org/x/sys/unix"

// claimLock takes the claim's lock on fd, an open file description
// lock (F_OFD_SETLK); EAGAIN or EACCES if another holds it.
func claimLock(fd int) error {
	lk := unix.Flock_t{Type: unix.F_WRLCK}
	return unix.FcntlFlock(uintptr(fd), unix.F_OFD_SETLK, &lk)
}

// claimHeld tests for a claim's lock on fd (F_OFD_GETLK); it takes
// none.
func claimHeld(fd int) (bool, error) {
	lk := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(uintptr(fd), unix.F_OFD_GETLK, &lk); err != nil {
		return false, err
	}
	return lk.Type != unix.F_UNLCK, nil
}
