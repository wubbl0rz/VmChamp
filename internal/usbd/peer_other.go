//go:build !linux && !darwin

package usbd

import (
	"errors"
	"net"
)

// PeerUID: only Linux and macOS say.
func PeerUID(*net.UnixConn) (int, error) { return -1, errors.New("no peer credentials on this OS") }
