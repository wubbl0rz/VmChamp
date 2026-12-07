package netd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// TestModeSwitch switches a running Net filtered → internet → all →
// filtered over its control socket: each time the DNS, the host alias
// and the open flows go by the new mode.
func TestModeSwitch(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	host := netip.AddrPortFrom(Default.HostAlias(), port)
	f := filter(t, fmt.Sprintf("allow name/https ok.test:@https\nallow ip/tcp @host:%d\n", port))
	modes := func(m string) (Policy, bool, error) {
		switch m {
		case "filtered":
			return f, true, nil
		case "internet":
			return egress.Internet(), false, nil
		case "all":
			return egress.All(), true, nil
		}
		return nil, false, fmt.Errorf("no mode %s", m)
	}
	n, c, _ := vm(t, Config{Policy: f, HostAlias: true, Mode: "filtered", Modes: modes,
		upstream: filterResolver{net.DefaultResolver}, exists: mxOnly})
	s := guest(t, c)
	ctl := filepath.Join(t.TempDir(), "ctl")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	switchTo := func(m string) {
		t.Helper()
		if _, err := Control(ctx, ctl, "mode "+m); err != nil {
			t.Fatalf("mode %s: %v", m, err)
		}
		if got, err := Control(ctx, ctl, "mode"); err != nil || len(got) != 1 || got[0] != m {
			t.Fatalf("mode after the switch to %s: %q %v", m, got, err)
		}
	}
	// resolves: ads.test (no rule for it, the resolver knows it) answered.
	resolves := func(name string) bool {
		t.Helper()
		m := ask(t, s, false, name, dns.TypeA, 0)
		return m.Rcode == dns.RcodeSuccess && len(m.Answer) > 0
	}
	open := func() net.Conn {
		t.Helper()
		gc, err := dialGuest(ctx, s, host)
		if err != nil {
			t.Fatalf("host alias: %v", err)
		}
		roundTrip(t, gc)
		return gc
	}
	ended := func(gc net.Conn, what string) {
		t.Helper()
		gc.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := gc.Read(make([]byte, 1)); err == nil || err != io.EOF && !isReset(err) {
			t.Errorf("%s: the open flow did not end: %v", what, err)
		}
	}
	noHost := func(what string) {
		t.Helper()
		dctx, dcancel := context.WithTimeout(ctx, 2*time.Second)
		defer dcancel()
		if gc, err := dialGuest(dctx, s, host); err == nil {
			gc.Close()
			t.Errorf("%s: reached the host alias", what)
		}
	}

	// filtered: the rules' DNS, the host by its rule.
	if !resolves("ok.test.") || resolves("ads.test.") {
		t.Fatal("filtered: DNS not by the rules")
	}
	gc := open()

	switchTo("internet")
	ended(gc, "filtered → internet, the host")
	if !resolves("ads.test.") {
		t.Error("internet: ads.test not resolved")
	}
	noHost("internet")

	// A DNS over TCP connection of the host's resolver ends with a
	// switch to filtered.
	dc := dnsTCP(t, ctx, s)

	switchTo("all")
	if !resolves("ads.test.") {
		t.Error("all: ads.test not resolved")
	}
	gc = open()

	switchTo("filtered")
	ended(gc, "all → filtered, the host (into filtered every flow ends)")
	dc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := dc.Read(make([]byte, 1)); err == nil || !isReset(err) {
		t.Error("all → filtered: the DNS over TCP connection stayed")
	}
	if !resolves("ok.test.") || resolves("ads.test.") {
		t.Error("back in filtered: DNS not by the rules")
	}
	open().Close() // its rule allows the host

	// closed has no netd: no switch to it.
	if _, err := Control(ctx, ctl, "mode closed"); err == nil {
		t.Error("switched to closed")
	}
	if n.Mode() != "filtered" {
		t.Errorf("mode %q after a refused switch", n.Mode())
	}
}

// TestModeSwitchCuts: a switch ends exactly the flows the new mode
// refuses (all → internet: the host's, not the internet's).
func TestModeSwitchCuts(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	// Public addresses reach the echo server; the host alias too (all).
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	n, c, _ := vm(t, Config{Policy: egress.All(), HostAlias: true, Mode: "all", Dial: dial})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pub, err := dialGuest(ctx, s, netip.MustParseAddrPort("198.20.0.5:443"))
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, pub)
	hc, err := dialGuest(ctx, s, netip.AddrPortFrom(Default.HostAlias(), port))
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, hc)

	n.SetMode("internet", egress.Internet(), false)
	hc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := hc.Read(make([]byte, 1)); err == nil || !isReset(err) {
		t.Error("the flow to the host stayed")
	}
	roundTrip(t, pub) // the internet's stays
	pub.Close()
	if err := n.switchMode("internet"); err == nil {
		t.Error("switched without Config.Modes")
	}
}

// dnsTCP opens a DNS over TCP connection to netd and asks once on it.
func dnsTCP(t *testing.T, ctx context.Context, s *stack.Stack) net.Conn {
	t.Helper()
	c, err := gonet.DialContextTCP(ctx, s, tcpip.FullAddress{NIC: 1, Addr: addr(Default.Gateway()), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	q := new(dns.Msg)
	q.SetQuestion("ads.test.", dns.TypeA)
	dc := &dns.Conn{Conn: c}
	if err := dc.WriteMsg(q); err != nil {
		t.Fatal(err)
	}
	if _, err := dc.ReadMsg(); err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Time{})
	return c
}

// isReset tells whether err ended the connection: not a timeout.
func isReset(err error) bool {
	var ne net.Error
	return !errors.As(err, &ne) || !ne.Timeout()
}
