package usbd

import (
	"net"

	"golang.org/x/sys/unix"
)

// PeerUID is the uid of the process at c's other end.
func PeerUID(c *net.UnixConn) (int, error) {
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
