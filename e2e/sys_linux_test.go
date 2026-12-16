//go:build e2e

package e2e

import (
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// testCloexec makes a test socket close-on-exec at once.
const testCloexec = syscall.SOCK_CLOEXEC

// ptsUnlock unlocks the pty master fd and names its slave.
func ptsUnlock(fd int) (string, error) {
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return "", err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return "", err
	}
	return "/dev/pts/" + strconv.Itoa(n), nil
}

// statCtime is st's ctime in nanoseconds.
func statCtime(st *syscall.Stat_t) int64 { return st.Ctim.Nano() }
