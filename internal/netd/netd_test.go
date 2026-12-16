package netd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/sirupsen/logrus"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

var guestMAC = net.HardwareAddr{0x52, 0x54, 0, 0x12, 0x34, 0x56}

// The tests' network: vm gives it to a Config without one, guest and
// the checks use its addresses. useNet changes it for one test.
var (
	testNet   = Default
	Subnet    = testNet.Subnet
	Gateway   = testNet.Gateway()
	GuestIP   = testNet.Guest()
	HostAlias = testNet.HostAlias()
)

// useNet makes w the tests' network until t ends.
func useNet(t *testing.T, w Network) {
	old := testNet
	set := func(w Network) {
		testNet, Subnet, Gateway, GuestIP, HostAlias = w, w.Subnet, w.Gateway(), w.Guest(), w.HostAlias()
	}
	set(w)
	t.Cleanup(func() { set(old) })
}

// logs collects log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) log(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// waitLog waits for a line containing s.
func (l *logs) waitLog(t *testing.T, s string) {
	t.Helper()
	for range 200 {
		for _, line := range l.all() {
			if strings.Contains(line, s) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no log line with %q in %q", s, l.all())
}

// vm starts a Net with cfg on one end of a socketpair and returns the other.
func vm(t *testing.T, cfg Config) (*Net, net.Conn, *logs) {
	t.Helper()
	return vmOn(t, cfg, false)
}

// vmOn is vm, on a net.Pipe if pipe (no writev: the frames are copied).
func vmOn(t *testing.T, cfg Config, pipe bool) (*Net, net.Conn, *logs) {
	t.Helper()
	l := &logs{}
	cfg.Log = l.log
	if !cfg.Network.Valid() {
		cfg.Network = testNet
	}
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]net.Conn, 2)
	if pipe {
		conns[0], conns[1] = net.Pipe()
	} else {
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|testCloexec, 0)
		if err != nil {
			t.Fatal(err)
		}
		for i, fd := range fds {
			f := os.NewFile(uintptr(fd), "pair")
			conns[i], err = net.FileConn(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Serve(ctx, conns[0]) }()
	t.Cleanup(func() {
		cancel()
		conns[1].Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
		n.Close()
	})
	return n, conns[1], l
}

func writeFrame(t *testing.T, c net.Conn, frame []byte) {
	t.Helper()
	b := binary.BigEndian.AppendUint32(nil, uint32(len(frame)))
	if _, err := c.Write(append(b, frame...)); err != nil {
		t.Fatal(err)
	}
}

// frames reads frames from c into a channel until c closes.
func frames(c net.Conn) <-chan []byte {
	ch := make(chan []byte, 64)
	go func() {
		defer close(ch)
		r := bufio.NewReader(c)
		for {
			var size [4]byte
			if _, err := io.ReadFull(r, size[:]); err != nil {
				return
			}
			f := make([]byte, binary.BigEndian.Uint32(size[:]))
			if _, err := io.ReadFull(r, f); err != nil {
				return
			}
			ch <- f
		}
	}()
	return ch
}

// await returns the first IPv4 frame ok accepts, answering ARP for
// GuestIP meanwhile.
func await(t *testing.T, c net.Conn, ch <-chan []byte, ok func(header.IPv4) bool) header.IPv4 {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, open := <-ch:
			if !open {
				t.Fatal("connection closed")
			}
			eth := header.Ethernet(f)
			if eth.Type() == header.ARPProtocolNumber {
				answerARP(t, c, header.ARP(f[header.EthernetMinimumSize:]))
				continue
			}
			if eth.Type() != header.IPv4ProtocolNumber {
				continue
			}
			ip := header.IPv4(f[header.EthernetMinimumSize:])
			if ip.IsValid(len(ip)) && ok(ip) {
				return ip
			}
		case <-timeout:
			t.Fatal("no such frame")
		}
	}
}

func answerARP(t *testing.T, c net.Conn, req header.ARP) {
	if !req.IsValid() || req.Op() != header.ARPRequest || netip.AddrFrom4([4]byte(req.ProtocolAddressTarget())) != GuestIP {
		return
	}
	f := make([]byte, header.EthernetMinimumSize+header.ARPSize)
	header.Ethernet(f).Encode(&header.EthernetFields{
		SrcAddr: tcpip.LinkAddress(guestMAC),
		DstAddr: tcpip.LinkAddress(req.HardwareAddressSender()),
		Type:    header.ARPProtocolNumber,
	})
	a := header.ARP(f[header.EthernetMinimumSize:])
	a.SetIPv4OverEthernet()
	a.SetOp(header.ARPReply)
	copy(a.HardwareAddressSender(), guestMAC)
	copy(a.ProtocolAddressSender(), req.ProtocolAddressTarget())
	copy(a.HardwareAddressTarget(), req.HardwareAddressSender())
	copy(a.ProtocolAddressTarget(), req.ProtocolAddressSender())
	writeFrame(t, c, f)
}

// ipFrame frames an IPv4 packet from the guest to the gateway's MAC.
func ipFrame(src, dst netip.Addr, proto tcpip.TransportProtocolNumber, payload []byte, dstMAC net.HardwareAddr) []byte {
	f := make([]byte, header.EthernetMinimumSize+header.IPv4MinimumSize+len(payload))
	header.Ethernet(f).Encode(&header.EthernetFields{
		SrcAddr: tcpip.LinkAddress(guestMAC),
		DstAddr: tcpip.LinkAddress(dstMAC),
		Type:    header.IPv4ProtocolNumber,
	})
	ip := header.IPv4(f[header.EthernetMinimumSize:])
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(header.IPv4MinimumSize + len(payload)),
		TTL:         64,
		Protocol:    uint8(proto),
		SrcAddr:     addr(src),
		DstAddr:     addr(dst),
	})
	ip.SetChecksum(^ip.CalculateChecksum())
	copy(ip[header.IPv4MinimumSize:], payload)
	return f
}

func gwMAC() net.HardwareAddr {
	m, _ := net.ParseMAC(gatewayMAC)
	return m
}

func TestDHCP(t *testing.T) {
	t.Parallel()
	_, c, _ := vm(t, Config{Policy: egress.All()})
	ch := frames(c)
	d, err := dhcpv4.NewDiscovery(guestMAC)
	if err != nil {
		t.Fatal(err)
	}
	payload := d.ToBytes()
	u := make([]byte, header.UDPMinimumSize+len(payload))
	header.UDP(u).Encode(&header.UDPFields{SrcPort: 68, DstPort: 67, Length: uint16(len(u))})
	copy(u[header.UDPMinimumSize:], payload)
	src, dst := netip.IPv4Unspecified(), netip.AddrFrom4([4]byte{255, 255, 255, 255})
	sum := header.PseudoHeaderChecksum(udp.ProtocolNumber, addr(src), addr(dst), uint16(len(u)))
	header.UDP(u).SetChecksum(^checksum.Checksum(u, sum))
	writeFrame(t, c, ipFrame(src, dst, udp.ProtocolNumber, u, net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}))

	ip := await(t, c, ch, func(ip header.IPv4) bool {
		return ip.Protocol() == uint8(udp.ProtocolNumber) && header.UDP(ip.Payload()).DestinationPort() == 68
	})
	offer, err := dhcpv4.FromBytes(header.UDP(ip.Payload()).Payload())
	if err != nil {
		t.Fatal(err)
	}
	if offer.MessageType() != dhcpv4.MessageTypeOffer || !offer.YourIPAddr.Equal(GuestIP.AsSlice()) {
		t.Fatalf("offer %s", offer.Summary())
	}
	if r := offer.Router(); len(r) != 1 || !r[0].Equal(Gateway.AsSlice()) {
		t.Errorf("router %v", r)
	}
	if d := offer.DNS(); len(d) != 1 || !d[0].Equal(Gateway.AsSlice()) {
		t.Errorf("dns %v", d)
	}
	if mtu, err := dhcpv4.GetUint16(dhcpv4.OptionInterfaceMTU, offer.Options); err != nil || mtu != 1500 {
		t.Errorf("mtu %d %v", mtu, err)
	}
}

// guest is a fake VM: a second gVisor stack at GuestIP on the other end.
func guest(t *testing.T, c net.Conn) *stack.Stack {
	t.Helper()
	ch := channel.New(4096, 1500, tcpip.LinkAddress(guestMAC)) // no drops: they stall TCP
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	if err := tcpipErr(s.CreateNIC(1, ethernet.New(ch))); err != nil {
		t.Fatal(err)
	}
	if err := tcpipErr(s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: addr(GuestIP), PrefixLen: 24},
	}, stack.AddressProperties{})); err != nil {
		t.Fatal(err)
	}
	sub, _ := tcpip.NewSubnet(addr(Subnet.Addr()), tcpip.MaskFromBytes(net.CIDRMask(24, 32)))
	s.SetRouteTable([]tcpip.Route{
		{Destination: sub, NIC: 1},
		{Destination: header.IPv4EmptySubnet, Gateway: addr(Gateway), NIC: 1},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		s.Close()
	})
	go func() {
		for {
			pkt := ch.ReadContext(ctx)
			if pkt == nil {
				return
			}
			b := pkt.ToView().AsSlice()
			pkt.DecRef()
			out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
			if _, err := c.Write(append(out, b...)); err != nil {
				return
			}
		}
	}()
	go func() {
		for f := range frames(c) {
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(f)})
			ch.InjectInbound(0, pkt)
			pkt.DecRef()
		}
	}()
	return s
}

func dialGuest(ctx context.Context, s *stack.Stack, ap netip.AddrPort) (*gonet.TCPConn, error) {
	return gonet.DialContextTCP(ctx, s, tcpip.FullAddress{NIC: 1, Addr: addr(ap.Addr()), Port: ap.Port()}, ipv4.ProtocolNumber)
}

type fakeResolver struct{ *net.Resolver }

func (fakeResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if host == "example.test." {
		return []net.IPAddr{{IP: net.IPv4(192, 0, 2, 7)}}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func TestDNS(t *testing.T) {
	t.Parallel()
	_, c, _ := vm(t, Config{Policy: egress.All(), upstream: fakeResolver{net.DefaultResolver}})
	s := guest(t, c)
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return gonet.DialUDP(s, nil, &tcpip.FullAddress{NIC: 1, Addr: addr(Gateway), Port: 53}, ipv4.ProtocolNumber)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := r.LookupIP(ctx, "ip4", "example.test")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.IPv4(192, 0, 2, 7)) {
		t.Fatalf("lookup: %v %v", ips, err)
	}
	if _, err := r.LookupIP(ctx, "ip4", "nothere.test"); err == nil {
		t.Fatal("nothere.test resolved")
	}
}

// echoTCP listens on host loopback and echoes one line back per conn.
func echoTCP(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	return ln
}

func roundTrip(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "hello\n" {
		t.Fatalf("read %q, %v", line, err)
	}
}

func TestTCP(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	var dialed []netip.AddrPort
	var mu sync.Mutex
	// Public addresses all reach the echo server.
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, ap)
		mu.Unlock()
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: egress.Internet(), Dial: dial})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pub := netip.MustParseAddrPort("198.20.0.5:443")
	gc, err := dialGuest(ctx, s, pub)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, gc)
	gc.Close()
	if len(dialed) != 1 || dialed[0] != pub {
		t.Errorf("dialed %v", dialed)
	}

	// No alias: nothing answers ARP for it (the guest's probes short:
	// it gives up after them).
	nud := stack.DefaultNUDConfigurations()
	nud.RetransmitTimer = 50 * time.Millisecond
	s.SetNUDConfigurations(1, ipv4.ProtocolNumber, nud)
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(HostAlias, 80)); err == nil || !strings.Contains(err.Error(), "no route to host") {
		t.Errorf("the host alias: %v, want no route to host", err)
	}
	// 192.0.2.1:53: checkNoLAN's DNS canary, reset at once (not dialed).
	for _, ap := range []string{"192.168.1.1:80", "10.1.2.3:22", "10.0.2.1:22", "192.0.2.1:53"} {
		_, err := dialGuest(ctx, s, netip.MustParseAddrPort(ap))
		if !errors.Is(err, syscall.ECONNREFUSED) && (err == nil || !strings.Contains(err.Error(), "refused")) {
			t.Errorf("%s: %v, want refused", ap, err)
		}
		l.waitLog(t, "deny tcp "+ap)
	}
	if len(dialed) != 1 {
		t.Errorf("dialed %v", dialed)
	}
}

func TestHostAlias(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	_, c, _ := vm(t, Config{Policy: egress.All(), HostAlias: true})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(HostAlias, uint16(ln.Addr().(*net.TCPAddr).Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer gc.Close()
	roundTrip(t, gc)
}

// TestBulk moves 2 MiB from the host to the guest and back, on a
// socketpair (writev) and on a net.Pipe (frames copied).
func TestBulk(t *testing.T) {
	t.Parallel()
	data := make([]byte, 2<<20)
	for i := range data {
		data[i] = byte(i * 7 / 3)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.Write(data)
				c.(*net.TCPConn).CloseWrite()
				got, _ := io.ReadAll(c)
				if !bytes.Equal(got, data) {
					c.Write([]byte("bad upload"))
				}
			}()
		}
	}()
	for _, pipe := range []bool{false, true} {
		t.Run(fmt.Sprintf("pipe=%t", pipe), func(t *testing.T) {
			_, c, _ := vmOn(t, Config{Policy: egress.All(), HostAlias: true}, pipe)
			s := guest(t, c)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			gc, err := dialGuest(ctx, s, netip.AddrPortFrom(HostAlias, uint16(ln.Addr().(*net.TCPAddr).Port)))
			if err != nil {
				t.Fatal(err)
			}
			defer gc.Close()
			gc.SetDeadline(time.Now().Add(20 * time.Second))
			got := make([]byte, len(data))
			if _, err := io.ReadFull(gc, got); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("download: %v, equal %t", err, bytes.Equal(got, data))
			}
			if _, err := gc.Write(data); err != nil {
				t.Fatal(err)
			}
			gc.CloseWrite()
			if rest, err := io.ReadAll(gc); err != nil || len(rest) != 0 {
				t.Fatalf("upload: %q %v", rest, err)
			}
		})
	}
}

func TestUDP(t *testing.T) {
	t.Parallel()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			k, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(append([]byte("re:"), buf[:k]...), from)
		}
	}()
	port := uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	vet := policyFunc(func(ap netip.AddrPort, proto string) error {
		if ap.Addr() == loopback {
			return nil
		}
		return egress.Internet().VetAddr(ap, proto)
	})
	_, c, l := vm(t, Config{Policy: vet, HostAlias: true})
	s := guest(t, c)

	uc, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{NIC: 1, Addr: addr(HostAlias), Port: port}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	buf := make([]byte, 100)
	for _, m := range []string{"one", "two"} {
		uc.Write([]byte(m))
		uc.SetReadDeadline(time.Now().Add(5 * time.Second))
		k, err := uc.Read(buf)
		if err != nil || string(buf[:k]) != "re:"+m {
			t.Fatalf("read %q, %v", buf[:k], err)
		}
	}

	rc, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{NIC: 1, Addr: addr(netip.MustParseAddr("192.168.7.7")), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	rc.Write([]byte("q"))
	l.waitLog(t, "deny udp 192.168.7.7:53")
}

type policyFunc func(netip.AddrPort, string) error

func (f policyFunc) VetAddr(ap netip.AddrPort, proto string) error { return f(ap, proto) }

// freePort is a port of 127.0.0.1 that was free a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// freeLocal is 127.0.0.1 with a free port that listen took: another
// free port while listen finds its taken (by another test meanwhile).
func freeLocal(t *testing.T, listen func(local string) error) string {
	t.Helper()
	for range 5 {
		local := fmt.Sprintf("127.0.0.1:%d", freePort(t))
		err := listen(local)
		if err == nil {
			return local
		}
		if !strings.Contains(err.Error(), "address already in use") {
			t.Fatal(err)
		}
	}
	t.Fatal("no free port")
	return ""
}

// listenerOf is the listener of n's forward on local.
func listenerOf(t *testing.T, n *Net, local string) net.Listener {
	t.Helper()
	n.mu.Lock()
	defer n.mu.Unlock()
	f, ok := n.forwards[local]
	if !ok {
		t.Fatalf("%s is not forwarded", local)
	}
	return f.ln
}

// stopped checks that ln, a removed forward's listener on local, takes
// no connection any more. Not by dialing a TCP local: the port is free
// once removed, and under go test ./... another test may listen on it
// at once (it did: "removed forward still listens"). A closed listener
// answers Accept with net.ErrClosed; the deadline in the past makes an
// open one answer at once too (a timeout), never block.
func stopped(t *testing.T, ln net.Listener, local string) {
	t.Helper()
	_ = ln.(interface{ SetDeadline(time.Time) error }).SetDeadline(time.Now())
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("%s: removed forward still listens (accept: %v)", local, err)
	}
	if strings.Contains(local, "/") {
		// A socket path in the test's own dir: no one else can take it.
		if c, err := net.Dial("unix", local); err == nil {
			c.Close()
			t.Errorf("%s: removed forward still listens", local)
		}
	}
}

func TestForward(t *testing.T) {
	t.Parallel()
	n, c, _ := vm(t, Config{Policy: egress.All()})
	s := guest(t, c)
	gl, err := gonet.ListenTCP(s, tcpip.FullAddress{NIC: 1, Addr: addr(GuestIP), Port: 22}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer gl.Close()
	go func() {
		for {
			c, err := gl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()

	ctl := filepath.Join(t.TempDir(), "ctl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	tcpLocal := freeLocal(t, func(local string) error {
		_, err := Control(ctx, ctl, "add "+local+"=22")
		return err
	})
	sock := filepath.Join(t.TempDir(), "ssh.sock")
	if _, err := Control(ctx, ctl, "add "+sock+"="+GuestIP.String()+":22"); err != nil {
		t.Fatal(err)
	}
	if _, err := Control(ctx, ctl, "add "+tcpLocal+"=23"); err == nil {
		t.Error("added twice")
	}
	list, err := Control(ctx, ctl, "list")
	if err != nil || len(list) != 2 {
		t.Fatalf("list %q %v", list, err)
	}
	for _, a := range [][2]string{{"tcp", tcpLocal}, {"unix", sock}} {
		hc, err := net.Dial(a[0], a[1])
		if err != nil {
			t.Fatal(err)
		}
		roundTrip(t, hc)
		hc.Close()
	}
	ln := listenerOf(t, n, tcpLocal)
	if _, err := Control(ctx, ctl, "remove "+tcpLocal); err != nil {
		t.Fatal(err)
	}
	stopped(t, ln, tcpLocal)
}

// serveGuest runs h for each connection to port on the guest.
func serveGuest(t *testing.T, s *stack.Stack, port uint16, h func(*gonet.TCPConn)) {
	t.Helper()
	gl, err := gonet.ListenTCP(s, tcpip.FullAddress{NIC: 1, Addr: addr(GuestIP), Port: port}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gl.Close() })
	go func() {
		for {
			c, err := gl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				h(c.(*gonet.TCPConn))
			}()
		}
	}()
}

type closeWriter interface {
	net.Conn
	CloseWrite() error
}

// TestForwardHalfClose: each side may stop sending and still receive, as
// ssh and scp need.
func TestForwardHalfClose(t *testing.T) {
	t.Parallel()
	n, c, _ := vm(t, Config{Policy: egress.All()})
	s := guest(t, c)
	const size = 1 << 20
	// 22 reads to EOF, then answers; 23 sends and half-closes, then reads.
	serveGuest(t, s, 22, func(c *gonet.TCPConn) {
		got, _ := io.Copy(io.Discard, c)
		fmt.Fprintf(c, "got %d\n", got)
	})
	read23 := make(chan int64, 2)
	serveGuest(t, s, 23, func(c *gonet.TCPConn) {
		c.Write(make([]byte, size))
		c.CloseWrite()
		got, _ := io.Copy(io.Discard, c)
		read23 <- got
	})
	dir := t.TempDir()
	add := func(spec string) error {
		f, err := ParseForward(spec, testNet)
		if err != nil {
			t.Fatal(err)
		}
		return n.AddForward(f)
	}
	tcp22 := freeLocal(t, func(local string) error { return add(local + "=22") })
	tcp23 := freeLocal(t, func(local string) error { return add(local + "=23") })
	for _, spec := range []string{dir + "/22.sock=22", dir + "/23.sock=23"} {
		if err := add(spec); err != nil {
			t.Fatal(err)
		}
	}
	dial := func(network, a string) closeWriter {
		hc, err := net.Dial(network, a)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { hc.Close() })
		hc.SetDeadline(time.Now().Add(10 * time.Second))
		return hc.(closeWriter)
	}
	for _, a := range [][3]string{{"tcp", tcp22, tcp23}, {"unix", dir + "/22.sock", dir + "/23.sock"}} {
		hc := dial(a[0], a[1])
		if _, err := hc.Write(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
		hc.CloseWrite()
		b, err := io.ReadAll(hc)
		if want := fmt.Sprintf("got %d\n", size); err != nil || string(b) != want {
			t.Errorf("%s: read %q %v, want %q", a[1], b, err, want)
		}

		hc = dial(a[0], a[2])
		got, err := io.Copy(io.Discard, hc)
		if err != nil || got != size {
			t.Errorf("%s: read %d %v", a[2], got, err)
		}
		if _, err := hc.Write([]byte("after eof")); err != nil {
			t.Fatal(err)
		}
		hc.CloseWrite()
		select {
		case got := <-read23:
			if got != int64(len("after eof")) {
				t.Errorf("%s: guest read %d", a[2], got)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: guest got no EOF", a[2])
		}
	}
}

// TestForwardRemoveOpen: removing a forward stops new connections only.
func TestForwardRemoveOpen(t *testing.T) {
	t.Parallel()
	n, c, _ := vm(t, Config{Policy: egress.All()})
	s := guest(t, c)
	serveGuest(t, s, 22, func(c *gonet.TCPConn) { io.Copy(c, c) })
	add := func(local string) error {
		return n.AddForward(Forward{Local: local, Guest: netip.AddrPortFrom(GuestIP, 22)})
	}
	sock := filepath.Join(t.TempDir(), "ssh.sock")
	for _, network := range []string{"tcp", "unix"} {
		local := sock
		if network == "tcp" {
			local = freeLocal(t, add)
		} else if err := add(local); err != nil {
			t.Fatal(err)
		}
		hc, err := net.Dial(network, local)
		if err != nil {
			t.Fatal(err)
		}
		defer hc.Close()
		roundTrip(t, hc)
		ln := listenerOf(t, n, local)
		if err := n.RemoveForward(local); err != nil {
			t.Fatal(err)
		}
		if err := n.RemoveForward(local); err == nil {
			t.Error("removed twice")
		}
		stopped(t, ln, local)
		roundTrip(t, hc)
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Errorf("socket left behind: %v", err)
	}
	if fs := n.Forwards(); len(fs) != 0 {
		t.Errorf("forwards %v", fs)
	}
}

func TestParseForward(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"127.0.0.1:2222=22":            "127.0.0.1:2222=10.0.2.15:22",
		"/run/a/ssh.sock=10.0.2.15:22": "/run/a/ssh.sock=10.0.2.15:22",
	}
	for in, want := range good {
		f, err := ParseForward(in, Default)
		if err != nil || f.String() != want {
			t.Errorf("%s: %v %v", in, f, err)
		}
	}
	for _, in := range []string{"2222=22", "0.0.0.0:2222=22", "127.0.0.1:2222", "127.0.0.1:1=8.8.8.8:22", "127.0.0.1:1=x"} {
		if _, err := ParseForward(in, Default); err == nil {
			t.Errorf("%s parsed", in)
		}
	}
}

// fakePing answers every echo request with a reply carrying kernel id 999.
type fakePing struct {
	sent    chan netip.Addr
	replies chan []byte
}

func (f *fakePing) Send(msg []byte, dst netip.Addr) error {
	f.sent <- dst
	r := append([]byte(nil), msg...)
	m := header.ICMPv4(r)
	m.SetType(header.ICMPv4EchoReply)
	m.SetIdent(999)
	f.replies <- r
	return nil
}

func (f *fakePing) Recv(buf []byte, deadline time.Time) (int, error) {
	select {
	case r := <-f.replies:
		return copy(buf, r), nil
	case <-time.After(time.Until(deadline)):
		return 0, os.ErrDeadlineExceeded
	}
}

func (f *fakePing) Close() error { return nil }

func echo(id, seq uint16) []byte {
	b := make([]byte, header.ICMPv4MinimumSize+4)
	m := header.ICMPv4(b)
	m.SetType(header.ICMPv4Echo)
	m.SetIdent(id)
	m.SetSequence(seq)
	copy(m.Payload(), "ping")
	m.SetChecksum(^checksum.Checksum(b, 0))
	return b
}

func icmpFrom(src netip.Addr) func(header.IPv4) bool {
	return func(ip header.IPv4) bool {
		return ip.Protocol() == uint8(header.ICMPv4ProtocolNumber) && netipAddr(ip.SourceAddress()) == src
	}
}

func TestPing(t *testing.T) {
	t.Parallel()
	fp := &fakePing{sent: make(chan netip.Addr, 8), replies: make(chan []byte, 8)}
	_, c, l := vm(t, Config{Policy: egress.Internet(), ping: func(netip.Addr, uint16) (pingConn, error) { return fp, nil }})
	ch := frames(c)
	dst := netip.MustParseAddr("1.1.1.1")
	writeFrame(t, c, ipFrame(GuestIP, dst, header.ICMPv4ProtocolNumber, echo(4321, 7), gwMAC()))
	if got := <-fp.sent; got != dst {
		t.Fatalf("sent to %s", got)
	}
	ip := await(t, c, ch, icmpFrom(dst))
	m := header.ICMPv4(ip.Payload())
	if m.Type() != header.ICMPv4EchoReply || m.Ident() != 4321 || m.Sequence() != 7 || string(m.Payload()) != "ping" {
		t.Fatalf("reply %v id %d seq %d %q", m.Type(), m.Ident(), m.Sequence(), m.Payload())
	}
	if checksum.Checksum(m, 0) != 0xffff || netipAddr(ip.DestinationAddress()) != GuestIP || !ip.IsChecksumValid() {
		t.Error("bad checksum or address")
	}

	// Refused: filtered, logged.
	lan := netip.MustParseAddr("192.168.1.1")
	writeFrame(t, c, ipFrame(GuestIP, lan, header.ICMPv4ProtocolNumber, echo(1, 1), gwMAC()))
	ip = await(t, c, ch, icmpFrom(Gateway))
	if m := header.ICMPv4(ip.Payload()); m.Type() != header.ICMPv4DstUnreachable || m.Code() != codeFiltered {
		t.Errorf("got %v/%v", m.Type(), m.Code())
	}
	l.waitLog(t, "deny icmp 192.168.1.1")

	// The gateway answers itself.
	writeFrame(t, c, ipFrame(GuestIP, Gateway, header.ICMPv4ProtocolNumber, echo(5, 1), gwMAC()))
	ip = await(t, c, ch, icmpFrom(Gateway))
	if m := header.ICMPv4(ip.Payload()); m.Type() != header.ICMPv4EchoReply || m.Ident() != 5 {
		t.Errorf("gateway: %v id %d", m.Type(), m.Ident())
	}
}

func TestPingEACCES(t *testing.T) {
	t.Parallel()
	_, c, l := vm(t, Config{Policy: egress.All(), ping: func(netip.Addr, uint16) (pingConn, error) {
		return nil, os.NewSyscallError("socket", syscall.EACCES)
	}})
	ch := frames(c)
	for i := range 2 {
		writeFrame(t, c, ipFrame(GuestIP, netip.MustParseAddr("1.1.1.1"), header.ICMPv4ProtocolNumber, echo(1, uint16(i)), gwMAC()))
		ip := await(t, c, ch, icmpFrom(Gateway))
		m := header.ICMPv4(ip.Payload())
		if m.Type() != header.ICMPv4DstUnreachable || m.Code() != codeFiltered {
			t.Fatalf("got %v/%v", m.Type(), m.Code())
		}
		// The quote is the request's IP header and 8 bytes.
		q := header.IPv4(m.Payload())
		if netipAddr(q.DestinationAddress()).String() != "1.1.1.1" || len(m.Payload()) != header.IPv4MinimumSize+8 {
			t.Errorf("quote %x", m.Payload())
		}
	}
	n := 0
	for _, line := range l.all() {
		if strings.Contains(line, "ping_group_range") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("logged %d times: %q", n, l.all())
	}
}

func TestDenyLog(t *testing.T) {
	t.Parallel()
	l, d := &logs{}, &logs{}
	n, err := New(Config{Policy: egress.Internet(), Log: l.log, Deny: d.log})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if _, ok := n.target(netip.MustParseAddrPort("192.168.1.1:80"), "tcp"); ok {
		t.Fatal("192.168.1.1 let through")
	}
	if got := d.all(); len(got) != 1 || got[0] != "deny tcp 192.168.1.1:80: 192.168.1.1 is a private address" {
		t.Errorf("deny log %q", got)
	}
	if got := l.all(); len(got) != 0 {
		t.Errorf("log %q", got)
	}
}

func TestInternet(t *testing.T) {
	t.Parallel()
	n, err := New(Config{Policy: egress.Internet()})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	// why vets a at port 80: "" if let through, else the deny log line.
	why := func(a netip.Addr) string {
		var line string
		n.deny = egress.NewLimiter(func(f string, v ...any) { line = fmt.Sprintf(f, v...) })
		if _, ok := n.target(netip.AddrPortFrom(a, 80), "tcp"); ok {
			return ""
		}
		return line
	}
	for a, want := range map[string]string{
		"127.0.0.1":       "a loopback address", // the guest's own, refused before the policy
		"10.1.1.1":        "10.1.1.1 is a private address",
		"172.16.0.1":      "172.16.0.1 is a private address",
		"192.168.0.1":     "192.168.0.1 is a private address",
		"100.64.0.1":      "100.64.0.1 is a reserved address",
		"169.254.169.254": "169.254.169.254 is a link-local address",
		"0.0.0.0":         "an unspecified address (0.0.0.0/8)", // refused before the policy (NETD-8)
		"0.1.2.3":         "an unspecified address (0.0.0.0/8)",
		"224.0.0.251":     "224.0.0.251 is a link-local address",
		"239.1.1.1":       "239.1.1.1 is a multicast address",
		"240.0.0.1":       "240.0.0.1 is a reserved address",
		"10.0.2.15":       "in the VM's subnet",
		"::1":             "not an IPv4 address",
		"2606:4700::1111": "not an IPv4 address",
		// Reserved ranges: IETF protocol assignments, benchmarking.
		"192.0.0.1":  "192.0.0.1 is a reserved address",
		"198.18.0.1": "198.18.0.1 is a reserved address",
		"198.19.9.9": "198.19.9.9 is a reserved address",
		// Documentation ranges: refused at once, not left to time out.
		"192.0.2.1":    "192.0.2.1 is a documentation address",
		"198.51.100.1": "198.51.100.1 is a documentation address",
		"203.0.113.5":  "203.0.113.5 is a documentation address",
	} {
		ap := netip.AddrPortFrom(netip.MustParseAddr(a), 80)
		if got := why(ap.Addr()); got != "deny tcp "+ap.String()+": "+want {
			t.Errorf("%s: %q, want %q", a, got, want)
		}
	}
	// Next to reserved ranges, but on the internet.
	for _, a := range []string{"1.1.1.1", "172.32.0.1", "198.20.0.1", "192.0.3.1", "198.51.101.1", "203.0.114.5"} {
		if got := why(netip.MustParseAddr(a)); got != "" {
			t.Errorf("%s: %q", a, got)
		}
	}
	// The host's own, whatever kind.
	for _, h := range egress.HostAddrs() {
		if !h.Is4() {
			continue
		}
		got := why(h)
		if got == "" {
			t.Errorf("host address %s let through", h)
		} else if egress.Special(h) == "" && !strings.HasSuffix(got, h.String()+" is an address of this host") {
			t.Errorf("host address %s: %q", h, got)
		}
	}
}

func TestMain(m *testing.M) {
	logrus.SetOutput(io.Discard) // gvisor-tap-vsock's chatter
	os.Exit(m.Run())
}

// While the VM boots, netd asks for its MAC every 100 ms, as long as
// before (3 s): a forward dialed early reaches it soon after it has its
// address.
func TestNUDConfig(t *testing.T) {
	t.Parallel()
	n, _, _ := vm(t, Config{Policy: egress.All()})
	c, err := n.stack.NUDConfigurations(nic, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	if c.RetransmitTimer != 100*time.Millisecond || c.MaxMulticastProbes != 30 || c.MaxUnicastProbes != 30 {
		t.Errorf("NUD %+v", c)
	}
}
