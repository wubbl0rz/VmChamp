package netd

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// The ssh forward's port is held from its choice on (audit VM-F3): the
// socket BindLoopback made stays bound, so no one else can take the port
// before netd serves it, and takes no connection before netd claimed
// the port and listens.
func TestBindLoopbackHeld(t *testing.T) {
	t.Parallel()
	f, port, err := BindLoopback()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if port == 0 {
		t.Fatal("no port")
	}
	// Taken: another listener there fails (FreePort closed it at once).
	if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		ln.Close()
		t.Fatal("another listened on the port bound for the forward")
	}
	// Not listening yet: a connection is refused, not queued.
	if c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c.Close()
		t.Fatal("a connection before netd listens")
	}
	// Another socket on the port, as BindLoopback binds, fails.
	s0, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(s0)
	if err := syscall.Bind(s0, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err == nil {
		t.Error("bound twice")
	}
	// Another BindLoopback gets another port.
	if g, p2, err := BindLoopback(); err != nil || p2 == port {
		t.Errorf("a second BindLoopback: port %d (%d), %v", p2, port, err)
	} else {
		g.Close()
	}
	// Nor any socket with SO_REUSEADDR (Linux shares a port among
	// sockets that bound it with SO_REUSEADDR and do not listen).
	s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(s)
	if err := syscall.SetsockoptInt(s, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(s, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err == nil {
		t.Error("another socket with SO_REUSEADDR bound the port")
	}
}

// A container's netd started again (RestartContainerNetd) after the
// last one ended: its forward gets a new socket on a free port, which the
// new netd claims and serves, though the last one's port was claimed in
// the same Ports.
func TestBindLoopbackRestart(t *testing.T) {
	t.Parallel()
	ports := NewPorts(t.TempDir())
	serve := func() (*Net, string) {
		n, err := New(Config{Policy: egress.Internet(), Network: testNet, Ports: ports})
		if err != nil {
			t.Fatal(err)
		}
		f, port, err := BindLoopback()
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close() // netd's is a dup
		local := fmt.Sprintf("127.0.0.1:%d", port)
		if err := n.AddForwardFD(mustDup(t, int(f.Fd())), Forward{Local: local, Guest: netip.AddrPortFrom(testNet.Guest(), 22)}); err != nil {
			t.Fatal(err)
		}
		c, err := net.DialTimeout("tcp4", local, time.Second)
		if err != nil {
			t.Fatalf("netd does not listen on %s: %v", local, err)
		}
		c.Close()
		return n, local
	}
	n, _ := serve()
	n.Close()
	n, local := serve()
	defer n.Close()
	if ln, err := net.Listen("tcp4", local); err == nil {
		ln.Close()
		t.Error("another listened on the port netd serves")
	}
}

func TestAddForwardFD(t *testing.T) {
	t.Parallel()
	ports := NewPorts(t.TempDir())
	n, err := New(Config{Policy: egress.Internet(), Network: testNet, Ports: ports})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	f, port, err := BindLoopback()
	if err != nil {
		t.Fatal(err)
	}
	local := fmt.Sprintf("127.0.0.1:%d", port)
	// As netd gets it: a dup, fd 3 in the child.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	gotFD, fw, err := ParseForwardFD(fmt.Sprintf("%d@%s=22", fd, local), testNet)
	if err != nil || gotFD != fd || fw.Local != local || fw.Guest != netip.AddrPortFrom(testNet.Guest(), 22) {
		t.Fatalf("ParseForwardFD: %d %v %v", gotFD, fw, err)
	}
	// Another address than the socket's: refused.
	if err := n.AddForwardFD(mustDup(t, fd), Forward{Local: "127.0.0.1:1", Guest: fw.Guest}); err == nil || !strings.Contains(err.Error(), "not bound to 127.0.0.1:1") {
		t.Fatalf("wrong local: %v", err)
	}
	if err := n.AddForwardFD(fd, fw); err != nil {
		t.Fatal(err)
	}
	if !ports.Has(uint16(port)) {
		t.Error("the port is not claimed")
	}
	c, err := net.DialTimeout("tcp4", local, time.Second)
	if err != nil {
		t.Fatalf("netd does not listen: %v", err)
	}
	c.Close()
	if got := n.Forwards(); len(got) != 1 || got[0] != fw {
		t.Errorf("forwards %v", got)
	}
	for _, bad := range []string{"2@127.0.0.1:1=22", "x@127.0.0.1:1=22", "3=22", "3@/run/s.sock=22", "3@10.0.0.1:1=22"} {
		if _, _, err := ParseForwardFD(bad, testNet); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}

func mustDup(t *testing.T, fd int) int {
	d, err := syscall.Dup(fd)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
