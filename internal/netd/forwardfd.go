package netd

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// A machine's ssh forward comes as a TCP socket its starter bound to
// 127.0.0.1 (BindLoopback) and handed down (an inherited fd), not as a
// port number: between a port's choice and netd's bind another local
// user could take it and get the user's ssh (audit VM-F3). The socket
// is bound but not listening, so no connection reaches it before netd
// claimed its port (Ports) and listens.

// BindLoopback is a TCP socket bound to 127.0.0.1 on a port of the
// kernel's choice, not listening, close-on-exec, and its port. Once
// bound, no other socket can take the port.
//
// SO_REUSEADDR is never set: Linux marks a port's bind bucket at its
// first bind as shared (fastreuse) if that socket had it, and then lets
// any later SO_REUSEADDR socket bind the port too, even after it was
// turned off again. So no port is ever bound again: a netd started anew
// gets a new one (ssh reads it at each connect), never its old one,
// which its dead predecessor's connections may still hold (TIME_WAIT).
func BindLoopback() (*os.File, int, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, 0, fmt.Errorf("a socket for 127.0.0.1: %w", err)
	}
	unix.CloseOnExec(fd)
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		unix.Close(fd)
		return nil, 0, fmt.Errorf("binding 127.0.0.1: %w", err)
	}
	sa, err := unix.Getsockname(fd)
	in, ok := sa.(*unix.SockaddrInet4)
	if err != nil || !ok {
		unix.Close(fd)
		return nil, 0, fmt.Errorf("the bound socket: %v", err)
	}
	return os.NewFile(uintptr(fd), "ssh-forward"), in.Port, nil
}

// ParseForwardFD parses FD@LOCAL=GUEST, as in 3@127.0.0.1:40022=22:
// the forward of the inherited socket FD, which must be bound to LOCAL
// (a loopback ip:port; GUEST as in ParseForward). LOCAL is there so that
// a look at netd's command line tells its port (engine's netdForwards).
func ParseForwardFD(s string, w Network) (fd int, f Forward, err error) {
	n, rest, ok := strings.Cut(s, "@")
	if fd, err = strconv.Atoi(n); !ok || err != nil || fd < 3 {
		return 0, f, fmt.Errorf("forward-fd %q: want FD@LOCAL=GUEST, FD an inherited socket (3 or more)", s)
	}
	if f, err = ParseForward(rest, w); err != nil {
		return 0, f, fmt.Errorf("forward-fd %q: %w", s, err)
	}
	if f.unix() {
		return 0, f, fmt.Errorf("forward-fd %q: LOCAL is a loopback ip:port", s)
	}
	return fd, f, nil
}

// AddForwardFD forwards the inherited socket fd as fw (ListenForwardFD).
func (n *Net) AddForwardFD(fd int, fw Forward) error {
	ln, release, err := ListenForwardFD(fd, fw, n.cfg.Ports)
	if err != nil {
		return err
	}
	return n.AddForwardListener(fw, ln, release)
}

// ListenForwardFD listens on the inherited socket fd (BindLoopback's, bound,
// maybe listening already) for fw: it must be a TCP socket bound to
// fw.Local; its port is claimed in p (nil: none) before it listens, until
// release (nil: no claim). fd is taken over (closed).
func ListenForwardFD(fd int, fw Forward, p *Ports) (ln net.Listener, release func(), err error) {
	f := os.NewFile(uintptr(fd), "forward-fd-"+strconv.Itoa(fd))
	if f == nil {
		return nil, nil, fmt.Errorf("forward-fd %d: no such fd", fd)
	}
	defer f.Close()
	typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || typ != unix.SOCK_STREAM {
		return nil, nil, fmt.Errorf("forward-fd %d: no stream socket (%v)", fd, err)
	}
	sa, err := unix.Getsockname(fd)
	in, ok := sa.(*unix.SockaddrInet4)
	if err != nil || !ok || netip.AddrPortFrom(netip.AddrFrom4(in.Addr), uint16(in.Port)).String() != fw.Local {
		return nil, nil, fmt.Errorf("forward-fd %d: not bound to %s (%v)", fd, fw.Local, err)
	}
	if p != nil {
		if release, err = p.Claim(uint16(in.Port)); err != nil {
			return nil, nil, fmt.Errorf("forward %s: %w", fw, err)
		}
	}
	if err = unix.Listen(fd, 128); err == nil {
		ln, err = net.FileListener(f) // a dup: f closes
	}
	if err != nil {
		if release != nil {
			release()
		}
		return nil, nil, fmt.Errorf("forward %s: %w", fw, err)
	}
	return ln, release, nil
}
