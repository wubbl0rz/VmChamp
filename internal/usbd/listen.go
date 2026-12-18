package usbd

import (
	"net"
	"os"
	"syscall"
)

// Listen listens on a new socket at path that every user may connect to
// (Server checks the peer's uid). The umask at bind gives it its mode: a
// chmod after it, as root, would follow a link put there in between.
func Listen(path string) (*net.UnixListener, error) {
	os.Remove(path)
	old := syscall.Umask(0o111)
	defer syscall.Umask(old)
	return net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
}
