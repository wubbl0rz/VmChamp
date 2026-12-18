package krun

import (
	"net"

	"golang.org/x/sys/unix"
)

// peerUID is the uid of the process at c's other end (as usbd.PeerUID:
// vmchamp-krun's source sum covers this package only).
func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	uid := -1
	var serr error
	err = raw.Control(func(fd uintptr) {
		var cr *unix.Ucred
		cr, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if serr == nil {
			uid = int(cr.Uid)
		}
	})
	if err == nil {
		err = serr
	}
	return uid, err
}
