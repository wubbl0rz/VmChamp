package netd

import "golang.org/x/sys/unix"

var sockShape = pingShape{ownID: true}

// pingSocket opens an unprivileged ICMP socket, non-blocking and
// close-on-exec.
func pingSocket() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
}
