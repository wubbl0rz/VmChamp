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
	f, port, err := BindLoopback(0)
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
	// The same port again (a container's netd started anew) is taken.
	if g, _, err := BindLoopback(port); err == nil {
		g.Close()
		t.Error("bound twice")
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

// A container's netd killed and started again on its port (the bridge):
// the dead netd's connections in TIME_WAIT do not keep the port, yet
// nothing else can bind it while the new socket holds it. Not parallel:
// the port is free a moment, for another test's socket to take.
func TestBindLoopbackTimeWait(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	done := make(chan struct{})
	go func() {
		defer close(done)
		if c, err := ln.Accept(); err == nil {
			c.Close() // the server side closes first: its TIME_WAIT
		}
	}()
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	<-done
	ln.Close()
	c.Read(make([]byte, 1))
	c.Close()
	f, got, err := BindLoopback(port)
	if err != nil {
		t.Fatalf("the port of a dead netd: %v", err)
	}
	defer f.Close()
	if got != port {
		t.Fatalf("port %d, want %d", got, port)
	}
	if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		ln.Close()
		t.Error("another listened on the port bound for the forward")
	}
	if g, _, err := BindLoopback(port); err == nil {
		g.Close()
		t.Error("bound twice")
	}
	// netd's listen on it (AddForwardFD).
	n, err := New(Config{Policy: egress.Internet(), Network: testNet, Ports: NewPorts(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.AddForwardFD(fd, Forward{Local: fmt.Sprintf("127.0.0.1:%d", port), Guest: netip.MustParseAddrPort("10.0.2.15:22")}); err != nil {
		t.Errorf("netd on the port of a dead netd: %v", err)
	}
	if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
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
	f, port, err := BindLoopback(0)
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
