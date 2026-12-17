// TEST ONLY: remove before merge to master.

package netd

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

func TestParseTestUDPFwd(t *testing.T) {
	for in, want := range map[string][]uint16{
		"47998-48000,48002,48010": {47998, 47999, 48000, 48002, 48010},
		"48010,47998":             {47998, 48010},
		"1024":                    {1024},
		"65535":                   {65535},
		"2000-2000":               {2000},
		"1024-1087":               nil, // 64 ports: filled below
	} {
		if in == "1024-1087" {
			for p := uint16(1024); p <= 1087; p++ {
				want = append(want, p)
			}
		}
		got, err := ParseTestUDPFwd(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", ",", "47998,", ",47998", "1023", "0", "65536", "99999", "-1", "+2000",
		"02000", "2000-1999", "2000-", "-2000", "2000--2001", "1024-1088", "2000,2000", "2000-2002,2001",
		" 2000", "2000 ", "2000;2001", "a", "0x800", "1024-1087,2000", "2000-2001-2002"} {
		if got, err := ParseTestUDPFwd(in); err == nil || !strings.Contains(err.Error(), TestUDPFwdEnv) {
			t.Errorf("%q: %v, %v; want an error naming %s", in, got, err, TestUDPFwdEnv)
		}
	}
	if got := FormatTestUDPFwd([]uint16{47998, 48010}); got != "47998,48010" {
		t.Errorf("FormatTestUDPFwd: %q", got)
	}
}

// freeUDPPort is a UDP port of 127.0.0.1 that was free a moment ago.
func freeUDPPort(t *testing.T) uint16 {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return uint16(c.LocalAddr().(*net.UDPAddr).Port)
}

func TestTestUDPFwdInUse(t *testing.T) {
	n, _, _ := vm(t, Config{Policy: policyFunc(func(_ netip.AddrPort, _ string) error { return nil })})
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	busy := uint16(c.LocalAddr().(*net.UDPAddr).Port)
	free := freeUDPPort(t)
	_, err = n.StartTestUDPFwd([]uint16{free, busy})
	if err == nil || !strings.Contains(err.Error(), TestUDPFwdEnv) || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("got %v, want port %d in use", err, busy)
	}
	// Nothing left bound.
	f, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(free)})
	if err != nil {
		t.Fatalf("port %d still bound: %v", free, err)
	}
	f.Close()
}

func TestTestUDPFwdRelay(t *testing.T) {
	old := testUDPPeerIdle
	testUDPPeerIdle = 500 * time.Millisecond
	t.Cleanup(func() { testUDPPeerIdle = old })

	// The policy refuses everything: the relay does not go by it.
	n, c, l := vm(t, Config{Policy: policyFunc(func(_ netip.AddrPort, _ string) error { return errLocal })})
	s := guest(t, c)
	port := freeUDPPort(t)
	stop, err := n.StartTestUDPFwd([]uint16{port})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// The guest's server on its port P (Sunshine).
	gs, err := gonet.DialUDP(s, &tcpip.FullAddress{NIC: 1, Addr: addr(GuestIP), Port: port}, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Close()
	gw := &net.UDPAddr{IP: net.IP(Gateway.AsSlice()), Port: int(port)}

	// The guest sending first, to no peer yet: dropped.
	gs.WriteTo([]byte("early"), gw)
	l.waitLog(t, "no host peer sent to it")

	// A host peer (Moonlight) sends first.
	hc, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer hc.Close()
	buf := make([]byte, 100)
	hc.Write([]byte("ping"))
	gs.SetReadDeadline(time.Now().Add(5 * time.Second))
	k, from, err := gs.ReadFrom(buf)
	if err != nil || string(buf[:k]) != "ping" {
		t.Fatalf("guest read %q, %v", buf[:k], err)
	}
	if ua := from.(*net.UDPAddr); !ua.IP.Equal(gw.IP) || ua.Port != int(port) {
		t.Fatalf("guest saw the peer as %v, want %v", from, gw)
	}
	// The guest answers, and later sends on its own (video): both reach
	// the peer.
	for _, m := range []string{"pong", "frame"} {
		gs.WriteTo([]byte(m), from)
		hc.SetReadDeadline(time.Now().Add(5 * time.Second))
		k, err := hc.Read(buf)
		if err != nil || string(buf[:k]) != m {
			t.Fatalf("host read %q, %v; want %q (not early)", buf[:k], err, m)
		}
	}
	// From another guest port: not relayed.
	other, err := gonet.DialUDP(s, &tcpip.FullAddress{NIC: 1, Addr: addr(GuestIP), Port: port + 1}, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.WriteTo([]byte("sneak"), gw)
	// After the idle time, the peer is forgotten: dropped.
	time.Sleep(testUDPPeerIdle + 100*time.Millisecond)
	gs.WriteTo([]byte("late"), from)
	hc.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if k, err := hc.Read(buf); err == nil {
		t.Fatalf("host read %q, want nothing", buf[:k])
	}
	// A second peer takes over the replies.
	h2, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	h2.Write([]byte("hi"))
	gs.SetReadDeadline(time.Now().Add(5 * time.Second))
	if k, _, err := gs.ReadFrom(buf); err != nil || string(buf[:k]) != "hi" {
		t.Fatalf("guest read %q, %v", buf[:k], err)
	}
	gs.WriteTo([]byte("back"), from)
	h2.SetReadDeadline(time.Now().Add(5 * time.Second))
	if k, err := h2.Read(buf); err != nil || string(buf[:k]) != "back" {
		t.Fatalf("second peer read %q, %v", buf[:k], err)
	}
}
