package netd

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// fakeTap is a SOCK_SEQPACKET pair standing in for a tap: one frame per
// read and write. tap goes to pumpTap, kernel is the other side.
func fakeTap(t *testing.T) (tap, kernel *os.File) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|testCloexec, 0)
	if err != nil {
		t.Fatal(err)
	}
	tap, kernel = os.NewFile(uintptr(fds[0]), "tap"), os.NewFile(uintptr(fds[1]), "kernel")
	t.Cleanup(func() { tap.Close(); kernel.Close() })
	return tap, kernel
}

// streamPair is a connected unix stream pair: the exec's stream.
func streamPair(t *testing.T) (a, b net.Conn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|testCloexec, 0)
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]net.Conn, 2)
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "pair")
		conns[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { conns[0].Close(); conns[1].Close() })
	return conns[0], conns[1]
}

func testFrame(n int, b byte) []byte {
	f := bytes.Repeat([]byte{b}, n)
	f[0], f[n-1] = 0xaa, 0x55
	return f
}

// TestPumpTap: frames from the tap come framed on the stream, in order,
// up to MTU's; framed ones from the stream come out of the tap as they
// went in; the end of the stream ends the pump without an error.
func TestPumpTap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the tap client runs only in a Linux container; macOS has no SOCK_SEQPACKET unix sockets")
	}
	t.Parallel()
	tap, kernel := fakeTap(t)
	stream, pump := streamPair(t)
	done := make(chan error, 1)
	go func() { done <- pumpTap(tap, pump, pump, MTU) }()

	sizes := []int{60, 1514, MTU + header14, 42}
	for i, n := range sizes {
		if _, err := kernel.Write(testFrame(n, byte(i))); err != nil {
			t.Fatal(err)
		}
	}
	ch := frames(stream)
	for i, n := range sizes {
		select {
		case f := <-ch:
			if !bytes.Equal(f, testFrame(n, byte(i))) {
				t.Fatalf("frame %d from the tap: %d bytes, want %d", i, len(f), n)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("frame %d from the tap did not come", i)
		}
	}

	for i, n := range sizes {
		writeFrame(t, stream, testFrame(n, byte(10+i)))
	}
	buf := make([]byte, 2*MTU)
	for i, n := range sizes {
		kernel.SetReadDeadline(time.Now().Add(5 * time.Second))
		got, err := kernel.Read(buf)
		if err != nil {
			t.Fatalf("frame %d to the tap: %v", i, err)
		}
		if !bytes.Equal(buf[:got], testFrame(n, byte(10+i))) {
			t.Fatalf("frame %d to the tap: %d bytes, want %d", i, got, n)
		}
	}

	stream.(*net.UnixConn).CloseWrite()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("pumpTap at the end of the stream: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pumpTap goes on after the stream ended")
	}
}

// TestPumpTapBigFrame: a frame larger than netd takes ends the pump.
func TestPumpTapBigFrame(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the tap client runs only in a Linux container; macOS has no SOCK_SEQPACKET unix sockets")
	}
	t.Parallel()
	tap, _ := fakeTap(t)
	stream, pump := streamPair(t)
	done := make(chan error, 1)
	go func() { done <- pumpTap(tap, pump, pump, MTU) }()
	writeFrame(t, stream, make([]byte, maxFrame+1))
	select {
	case err := <-done:
		if err == nil {
			t.Error("pumpTap took a frame of more than maxFrame")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pumpTap goes on")
	}
}

// TestTapNetd: the tap client speaks netd's link: an ARP request for
// the gateway from the tap gets the gateway's answer back on it.
func TestTapNetd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the tap client runs only in a Linux container; macOS has no SOCK_SEQPACKET unix sockets")
	}
	t.Parallel()
	_, c, _ := vm(t, Config{Policy: egress.All(), MTU: MTU})
	tap, kernel := fakeTap(t)
	go pumpTap(tap, c, c, MTU)

	mac, _ := net.ParseMAC(TapMAC)
	f := make([]byte, header.EthernetMinimumSize+header.ARPSize)
	header.Ethernet(f).Encode(&header.EthernetFields{
		SrcAddr: tcpip.LinkAddress(mac), DstAddr: header.EthernetBroadcastAddress, Type: header.ARPProtocolNumber,
	})
	a := header.ARP(f[header.EthernetMinimumSize:])
	a.SetIPv4OverEthernet()
	a.SetOp(header.ARPRequest)
	copy(a.HardwareAddressSender(), mac)
	g, ip := Gateway.As4(), GuestIP.As4()
	copy(a.ProtocolAddressSender(), ip[:])
	copy(a.ProtocolAddressTarget(), g[:])
	if _, err := kernel.Write(f); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2*MTU)
	for end := time.Now().Add(5 * time.Second); ; {
		kernel.SetReadDeadline(end)
		n, err := kernel.Read(buf)
		if err != nil {
			t.Fatalf("no ARP reply: %v", err)
		}
		eth := header.Ethernet(buf[:n])
		if eth.Type() != header.ARPProtocolNumber {
			continue
		}
		r := header.ARP(buf[header.EthernetMinimumSize:n])
		if r.Op() == header.ARPReply && bytes.Equal(r.ProtocolAddressSender(), g[:]) {
			if !bytes.Equal(r.HardwareAddressSender(), gwMAC()) || string(eth.DestinationAddress()) != string(mac) {
				t.Errorf("ARP reply from %s to %s", net.HardwareAddr(r.HardwareAddressSender()), net.HardwareAddr(eth.DestinationAddress()))
			}
			return
		}
	}
}

// TestWriteResolv: a file is written in place, a symlink is replaced by
// a file (its target stays as it was).
func TestWriteResolv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := Network{netip.MustParsePrefix("10.0.3.0/24")}
	want := "nameserver 10.0.3.1\n"

	file := filepath.Join(dir, "resolv.conf")
	os.WriteFile(file, []byte("nameserver 192.0.2.1\nsearch example\n"), 0o644)
	if err := writeResolv(file, w); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("file: %q", b)
	}

	sub := filepath.Join(dir, "etc")
	os.Mkdir(sub, 0o755)
	target := filepath.Join(dir, "stub")
	os.WriteFile(target, []byte("nameserver 127.0.0.53\n"), 0o644)
	link := filepath.Join(sub, "resolv.conf")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeResolv(link, w); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the symlink is not a file now: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(link); string(b) != want {
		t.Errorf("for the symlink: %q", b)
	}
	if b, _ := os.ReadFile(target); string(b) != "nameserver 127.0.0.53\n" {
		t.Errorf("the symlink's target changed: %q", b)
	}

	missing := filepath.Join(dir, "none", "resolv.conf")
	os.Mkdir(filepath.Dir(missing), 0o755)
	if err := writeResolv(missing, w); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(missing); string(b) != want {
		t.Errorf("missing: %q", b)
	}
}
