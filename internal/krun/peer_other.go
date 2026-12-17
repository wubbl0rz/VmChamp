//go:build !linux && !darwin

package krun

import (
	"errors"
	"net"
)

// peerUID: only Linux and macOS say.
func peerUID(*net.UnixConn) (int, error) { return -1, errors.New("no peer credentials on this OS") }
