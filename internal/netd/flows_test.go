package netd

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// setVar sets *p to v until t ends.
func setVar[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// waitFor waits up to 5 s for ok.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", what)
}

// closeConn is a net.Conn that notes its Close.
type closeConn struct {
	net.Conn
	closed func()
}

func (c closeConn) Close() error {
	c.closed()
	return c.Conn.Close()
}

// TestUDPFlowLimit: a guest that opens flows to a target that never
// answers keeps limits.maxUDP of them: a new one closes the one idle the
// longest (not the oldest); they end after limits.udpUnanswered.
func TestUDPFlowLimit(t *testing.T) {
	setVar(t, &limits.maxUDP, 4)
	setVar(t, &limits.udpUnanswered, 2*time.Second)
	silent, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	var mu sync.Mutex
	var dialed, closed []uint16 // the destination ports
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		c, err := dialNet(ctx, network, silent.LocalAddr().(*net.UDPAddr).AddrPort())
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		dialed = append(dialed, ap.Port())
		return closeConn{c, func() {
			mu.Lock()
			defer mu.Unlock()
			if !slices.Contains(closed, ap.Port()) {
				closed = append(closed, ap.Port())
			}
		}}, nil
	}
	ports := func(p *[]uint16) []uint16 {
		mu.Lock()
		defer mu.Unlock()
		return slices.Sorted(slices.Values(*p))
	}
	n, c, l := vm(t, Config{Policy: egress.Internet(), Dial: dial})
	s := guest(t, c)
	// got waits for the datagram q at the target.
	buf := make([]byte, 64)
	got := func(q string) {
		t.Helper()
		silent.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			k, _, err := silent.ReadFrom(buf)
			if err != nil {
				t.Fatalf("no %s: %v", q, err)
			}
			if string(buf[:k]) == q {
				return
			}
		}
	}
	flows := map[uint16]*gonet.UDPConn{}
	open := func(port uint16) {
		t.Helper()
		to := &tcpip.FullAddress{NIC: 1, Addr: addr(netip.MustParseAddr("198.20.0.5")), Port: port}
		uc, err := gonet.DialUDP(s, nil, to, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { uc.Close() })
		flows[port] = uc
		q := fmt.Sprint(port)
		uc.Write([]byte(q))
		got(q)
	}
	for port := uint16(1); port <= 4; port++ {
		open(port)
		time.Sleep(20 * time.Millisecond)
	}
	// Flow 1 moves again: flow 2 is idle the longest now.
	flows[1].Write([]byte("1 again"))
	got("1 again")
	open(5)
	l.waitLog(t, "udp 198.20.0.5:5: 4 udp flows open, the most a machine gets: closed the one idle the longest")
	waitFor(t, "flow 2 closed", func() bool { return slices.Equal(ports(&closed), []uint16{2}) })
	if got := n.udpFlows.Load(); got != 4 {
		t.Errorf("%d flows open", got)
	}
	open(6)
	waitFor(t, "flow 3 closed", func() bool { return slices.Equal(ports(&closed), []uint16{2, 3}) })
	if got := ports(&dialed); !slices.Equal(got, []uint16{1, 2, 3, 4, 5, 6}) {
		t.Errorf("dialed %v", got)
	}
	waitFor(t, "end of the unanswered flows", func() bool { return n.udpFlows.Load() == 0 })
	if got := ports(&closed); len(got) != 6 {
		t.Errorf("closed %v", got)
	}
}

// TestTCPFlowLimit: past limits.maxTCP a connection is reset; idle ones
// end after limits.tcpIdle, which makes room again.
func TestTCPFlowLimit(t *testing.T) {
	setVar(t, &limits.maxTCP, 3)
	setVar(t, &limits.tcpIdle, 500*time.Millisecond)
	ln := echoTCP(t)
	dial := func(ctx context.Context, network string, _ netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	n, c, l := vm(t, Config{Policy: egress.Internet(), Dial: dial})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pub := netip.MustParseAddrPort("198.20.0.5:443")
	var open []net.Conn
	for range 3 {
		gc, err := dialGuest(ctx, s, pub)
		if err != nil {
			t.Fatal(err)
		}
		defer gc.Close()
		roundTrip(t, gc)
		open = append(open, gc)
	}
	if _, err := dialGuest(ctx, s, pub); err == nil {
		t.Fatal("a fourth connection")
	}
	l.waitLog(t, "deny tcp 198.20.0.5:443: 3 tcp flows open")

	// Kept busy past limits.tcpIdle: stays open.
	for range 4 {
		time.Sleep(200 * time.Millisecond)
		roundTrip(t, open[0])
	}
	// The idle two ended.
	for _, gc := range open[1:] {
		gc.SetReadDeadline(time.Now().Add(5 * time.Second))
		if k, err := gc.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("idle connection: read %d, %v", k, err)
		}
	}
	waitFor(t, "room again", func() bool { return n.tcpFlows.Load() == 1 })
	gc, err := dialGuest(ctx, s, pub)
	if err != nil {
		t.Fatal(err)
	}
	defer gc.Close()
	roundTrip(t, gc)
}
