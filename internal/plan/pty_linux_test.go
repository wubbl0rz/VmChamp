package plan

import (
	"strconv"

	"golang.org/x/sys/unix"
)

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
