package netd

import (
	"net"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"
)

// pingSocket opens an unprivileged ICMP socket, non-blocking and
// close-on-exec.
func pingSocket() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
}

// sockPing: the kernel sets the id and the checksum, and gives the socket
// the replies with its id only.
type sockPing struct{ c net.PacketConn }

func newSockPing(c net.PacketConn) pingConn { return sockPing{c} }

func (s sockPing) Send(msg []byte, dst netip.Addr) error {
	_, err := s.c.WriteTo(msg, &net.UDPAddr{IP: dst.AsSlice()})
	return err
}

func (s sockPing) Recv(buf []byte, deadline time.Time) (int, error) {
	s.c.SetReadDeadline(deadline)
	n, _, err := s.c.ReadFrom(buf)
	return n, err
}

func (s sockPing) Close() error { return s.c.Close() }
