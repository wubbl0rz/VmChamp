//go:build !linux

package bridge

// Fallbacks for what the bridge reads from /proc on Linux
// (forward_linux.go, lock_linux.go).

import (
	"net"
	"strconv"
	"syscall"
	"time"
)

// listening tells whether something listens on 127.0.0.1:port. With no
// /proc/net/tcp here it dials: unlike on Linux, the forward's ssh then
// passes one empty connection on to the machine's port.
func listening(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// hasOpen tells whether process pid may hold the lock file at path. With
// no /proc/<pid>/fd here it only tells whether pid exists: a PID reused
// since passes.
func hasOpen(pid int, path string) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
