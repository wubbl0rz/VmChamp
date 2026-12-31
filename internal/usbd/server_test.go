package usbd

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

func startServer(t *testing.T, v *Virtual, uid int) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "usbd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	// A connection's last line may come after the test, where t.Logf panics.
	var mu sync.Mutex
	over := false
	s := &Server{B: v, UID: uid, Version: "test", Log: func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			t.Logf(format, args...)
		}
	}}
	t.Cleanup(func() { mu.Lock(); over = true; mu.Unlock() })
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	t.Cleanup(func() { l.Close(); <-done })
	return sock
}

func dial(t *testing.T, sock string) *Client {
	t.Helper()
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// pair is a connected pair of unix sockets: the daemon gets one, the test
// is the guest on the other.
func pair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	conv := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "pair")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	a, b := conv(fds[0]), conv(fds[1])
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func TestAttachServesAndDetaches(t *testing.T) {
	v := NewVirtual()
	sock := startServer(t, v, os.Getuid())
	c := dial(t, sock)
	if ver, err := c.Hello(); err != nil || ver != "test" {
		t.Fatalf("hello: %q %v", ver, err)
	}
	daemonEnd, guestEnd := pair(t)
	id, err := c.Attach(VirtualLocation, "1209:0001", daemonEnd)
	if err != nil {
		t.Fatal(err)
	}
	daemonEnd.Close()
	guestEnd.SetDeadline(time.Now().Add(10 * time.Second))
	d, err := usbip.Import(guestEnd)
	if err != nil {
		t.Fatal(err)
	}
	if d.Vendor != usbip.ACMVendor || d.BusNum != VirtualLocation>>24 {
		t.Fatalf("imported %+v", d)
	}
	if as, err := c.List(); err != nil || len(as) != 1 || as[0].ID != id || as[0].Spec != "1209:0001" {
		t.Fatalf("list: %+v %v", as, err)
	}
	// The same device twice: refused.
	d2, _ := pair(t)
	if _, err := c.Attach(VirtualLocation, "1209:0001", d2); err == nil || !strings.Contains(err.Error(), "another machine") {
		t.Fatalf("second attach: %v", err)
	}
	if err := c.Detach(id); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(guestEnd); err != nil {
		t.Fatalf("after detach: %v", err)
	}
	if as, _ := c.List(); len(as) != 0 {
		t.Fatalf("list after detach: %+v", as)
	}
	// Free again: a new attach works.
	d3, g3 := pair(t)
	if _, err := c.Attach(VirtualLocation, "1209:0001", d3); err != nil {
		t.Fatalf("attach after detach: %v", err)
	}
	d3.Close() // the daemon has its own copy
	g3.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := usbip.Import(g3); err != nil {
		t.Fatal(err)
	}
	// The session's end gives it back: the guest's connection ends.
	c.Close()
	if _, err := io.ReadAll(g3); err != nil {
		t.Fatalf("after close: %v", err)
	}
}

func TestAttachRefuses(t *testing.T) {
	sock := startServer(t, NewVirtual(), os.Getuid())
	c := dial(t, sock)
	for _, tc := range []struct {
		loc  uint32
		spec string
		want string
	}{
		{VirtualKeyboard, "05ac:024f", "keyboard or pointing device"},
		{VirtualLocation, "1209:0002", "not 1209:0002"},
		{VirtualLocation, "1209:0001:OTHER", "not 1209:0001:OTHER"},
		{0x12345678, "1209:0001", "no USB device"},
		{VirtualLocation, "nonsense", "vendor:product"},
	} {
		d, _ := pair(t)
		if _, err := c.Attach(tc.loc, tc.spec, d); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("attach %08x %s: %v, want %q", tc.loc, tc.spec, err, tc.want)
		}
	}
	// An attach without a connection.
	if _, err := c.do(Request{Op: OpAttach, Location: VirtualLocation, Spec: "1209:0001"}, -1); err == nil {
		t.Error("attach without fd worked")
	}
}

func TestOtherUserRefused(t *testing.T) {
	sock := startServer(t, NewVirtual(), os.Getuid()+1)
	c := dial(t, sock)
	if _, err := c.Hello(); err == nil {
		t.Fatal("another user's connection was answered")
	}
}

func TestClaimCapturesOnArrival(t *testing.T) {
	v := NewVirtual()
	sock := startServer(t, v, os.Getuid())
	c := dial(t, sock)
	if err := c.Claim([]string{"1209:0001"}); err != nil {
		t.Fatal(err)
	}
	v.Unplug()
	v.Plug() // re-enumerates: captured at once
	v.mu.Lock()
	n := v.Captures
	v.mu.Unlock()
	if n != 1 {
		t.Fatalf("captures after the arrival: %d", n)
	}
	d, g := pair(t)
	if _, err := c.Attach(VirtualLocation, "1209:0001", d); err != nil {
		t.Fatal(err)
	}
	d.Close()
	v.mu.Lock()
	n = v.Captures
	v.mu.Unlock()
	if n != 1 {
		t.Fatalf("the attach captured again: %d", n)
	}
	g.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := usbip.Import(g); err != nil {
		t.Fatal(err)
	}
	// Unplugged while attached: the guest's connection ends.
	v.Unplug()
	if _, err := io.ReadAll(g); err != nil {
		t.Fatal(err)
	}
	// A keyboard never: claims do not reach it.
	if err := c.Claim([]string{"05ac:024f"}); err != nil {
		t.Fatal(err)
	}
}

func TestRequestTooLong(t *testing.T) {
	sock := startServer(t, NewVirtual(), os.Getuid())
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte(strings.Repeat("x", maxLine+8192)))
	if _, err := io.ReadAll(c); err != nil && !strings.Contains(err.Error(), "reset") {
		t.Fatal(err)
	}
}
