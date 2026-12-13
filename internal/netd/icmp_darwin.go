package netd

import (
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// pingSocket opens an unprivileged ICMP socket, non-blocking and
// close-on-exec (no SOCK_NONBLOCK|SOCK_CLOEXEC here: set after).
func pingSocket() (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// sockPing: macOS leaves the id and the checksum to the sender, hands over
// the IP header too, and gives each socket the replies to all pings of the
// host, other machines' and other users' included. So each sockPing has an
// id of its own, and takes only replies with it from where it sent to.
type sockPing struct {
	c  net.PacketConn
	id uint16

	mu  sync.Mutex
	dst netip.Addr
}

func newSockPing(c net.PacketConn) pingConn {
	return &sockPing{c: c, id: uint16(rand.Uint32())}
}

func (s *sockPing) Send(msg []byte, dst netip.Addr) error {
	s.mu.Lock()
	s.dst = dst
	s.mu.Unlock()
	m := header.ICMPv4(msg)
	m.SetIdent(s.id)
	m.SetChecksum(0)
	m.SetChecksum(^checksum.Checksum(m, 0))
	_, err := s.c.WriteTo(m, &net.UDPAddr{IP: dst.AsSlice()})
	return err
}

func (s *sockPing) Recv(buf []byte, deadline time.Time) (int, error) {
	s.c.SetReadDeadline(deadline)
	for {
		n, _, err := s.c.ReadFrom(buf)
		if err != nil {
			return 0, err
		}
		s.mu.Lock()
		dst := s.dst
		s.mu.Unlock()
		if m, ok := ownReply(buf[:n], s.id, dst); ok {
			return copy(buf, m), nil
		}
	}
}

// ownReply is the ICMP message of the IPv4 packet b if it is an echo reply
// from src with the id id. The kernel may have changed the header's total
// length (host byte order, less the header): only its own length counts.
func ownReply(b []byte, id uint16, src netip.Addr) ([]byte, bool) {
	if len(b) < header.IPv4MinimumSize {
		return nil, false
	}
	ip := header.IPv4(b)
	hl := int(ip.HeaderLength())
	if hl < header.IPv4MinimumSize || len(b) < hl+header.ICMPv4MinimumSize || netipAddr(ip.SourceAddress()) != src {
		return nil, false
	}
	m := header.ICMPv4(b[hl:])
	return m, m.Type() == header.ICMPv4EchoReply && m.Ident() == id
}

func (s *sockPing) Close() error { return s.c.Close() }
