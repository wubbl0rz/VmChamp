//go:build !linux

package bridge

// Fallbacks for what the bridge reads from /proc on Linux
// (forward_linux.go).

import (
	"net"
	"strconv"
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
