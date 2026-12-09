//go:build !linux

package bridge

import (
	"errors"
	"net"
	"time"
)

// The host socket needs a peer credential check; only on Linux so far
// (sock_linux.go). macOS later: LOCAL_PEERCRED.

var errNoSocket = errors.New("the host socket needs a Linux host so far")

func listenSock(path string) (net.Listener, error) { return nil, errNoSocket }

func dialSock(path string, wait time.Duration) (net.Conn, error) { return nil, errNoSocket }

func peerIsUser(c net.Conn) error { return errNoSocket }
