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

// BindLoopback is a TCP socket bound to 127.0.0.1:port (0: the kernel's
// choice), not listening, close-on-exec, and its port. A port that is
// taken is an error. SO_REUSEADDR only for the bind: connections of a
// netd that died (TIME_WAIT) do not keep its port from the next one;
// once bound, no other socket can take the port.
func BindLoopback(port int) (*os.File, int, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, 0, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		unix.Close(fd)
		return nil, 0, err
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		unix.Close(fd)
		return nil, 0, fmt.Errorf("binding 127.0.0.1:%d: %w", port, err)
	}
	// Off again once bound: Linux lets another socket share the port
	// only if both have it.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 0); err != nil {
		unix.Close(fd)
		return nil, 0, err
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

// AddForwardFD forwards the inherited socket fd (BindLoopback's, bound,
// maybe listening already) as fw: it must be a TCP socket bound to
// fw.Local; its port is claimed before it listens. fd is taken over
// (closed).
func (n *Net) AddForwardFD(fd int, fw Forward) error {
	f := os.NewFile(uintptr(fd), "forward-fd-"+strconv.Itoa(fd))
	if f == nil {
		return fmt.Errorf("forward-fd %d: no such fd", fd)
	}
	defer f.Close()
	typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || typ != unix.SOCK_STREAM {
		return fmt.Errorf("forward-fd %d: no stream socket (%v)", fd, err)
	}
	sa, err := unix.Getsockname(fd)
	in, ok := sa.(*unix.SockaddrInet4)
	if err != nil || !ok || netip.AddrPortFrom(netip.AddrFrom4(in.Addr), uint16(in.Port)).String() != fw.Local {
		return fmt.Errorf("forward-fd %d: not bound to %s (%v)", fd, fw.Local, err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.forwards[fw.Local]; ok {
		return fmt.Errorf("%s is forwarded already", fw.Local)
	}
	var release func()
	if n.cfg.Ports != nil {
		if release, err = n.cfg.Ports.Claim(uint16(in.Port)); err != nil {
			return fmt.Errorf("forward %s: %w", fw, err)
		}
	}
	fail := func(err error) error {
		if release != nil {
			release()
		}
		return fmt.Errorf("forward %s: %w", fw, err)
	}
	// SO_REUSEADDR back on for the listen (as BindLoopback's bind: a dead
	// netd's TIME_WAIT); listening, no other socket can bind the port, and
	// one that bound in between makes this listen fail, not take it.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return fail(err)
	}
	if err := unix.Listen(fd, 128); err != nil {
		return fail(err)
	}
	ln, err := net.FileListener(f) // a dup: f closes
	if err != nil {
		return fail(err)
	}
	n.forwards[fw.Local] = &forward{fw, ln, release}
	go n.accept(fw, ln)
	return nil
}
