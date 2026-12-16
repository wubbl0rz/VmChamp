//go:build !linux

package netd

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// macOS's shape; other BSDs have no ICMP datagram sockets.
var sockShape = pingShape{ipHeader: true}

// pingSocket opens an unprivileged ICMP socket, non-blocking and
// close-on-exec (no SOCK_NONBLOCK|SOCK_CLOEXEC here: set after).
func pingSocket() (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
