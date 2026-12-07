package netd

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

func TestNetworkAddresses(t *testing.T) {
	t.Parallel()
	w, err := ParseNetwork("10.0.3.0/24")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{w.Gateway().String(), w.Guest().String(), w.HostAlias().String(), w.Broadcast().String(), w.String()}
	if want := []string{"10.0.3.1", "10.0.3.15", "10.0.3.254", "10.0.3.255", "10.0.3.0/24"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if (Network{}).Guest() != Default.Guest() || (Network{}).Or() != Default || Default.Guest().String() != "10.0.2.15" {
		t.Error("the zero Network is not Default")
	}
	for _, bad := range []string{"10.0.3.1/24", "10.0.0.0/16", "fd00::/64", "x", ""} {
		if _, err := ParseNetwork(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestChoose(t *testing.T) {
	t.Parallel()
	p := netip.MustParsePrefix
	n := func(s string) Network { return Network{p(s)} }
	for _, c := range []struct {
		name  string
		prev  Network
		taken []netip.Prefix
		want  Network
		ok    bool
	}{
		{"free host", Network{}, []netip.Prefix{p("192.168.1.0/24"), p("172.17.0.0/16")}, Default, true},
		{"host on 10.0.2.0/24", Network{}, []netip.Prefix{p("10.0.2.0/24")}, n("10.0.3.0/24"), true},
		{"10.0.3 taken too", Network{}, []netip.Prefix{p("10.0.2.0/24"), p("10.0.3.0/24")}, n("10.0.4.0/24"), true},
		{"a wider net", Network{}, []netip.Prefix{p("10.0.0.0/22")}, n("10.0.4.0/24"), true},
		{"a narrow route into it", Network{}, []netip.Prefix{p("10.0.2.2/32")}, n("10.0.3.0/24"), true},
		{"10/8 routed", Network{}, []netip.Prefix{p("10.0.0.0/8")}, n("172.16.2.0/24"), true},
		{"prev kept", n("10.0.4.0/24"), []netip.Prefix{p("192.168.1.0/24")}, n("10.0.4.0/24"), true},
		{"prev kept, not a candidate", n("10.9.9.0/24"), nil, n("10.9.9.0/24"), true},
		{"prev taken now", n("10.0.3.0/24"), []netip.Prefix{p("10.0.3.0/24")}, Default, true},
		{"all taken", Network{}, []netip.Prefix{p("10.0.0.0/8"), p("172.16.0.0/12")}, Default, false},
	} {
		got, ok := Choose(c.prev, c.taken)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestParseRoutes(t *testing.T) {
	t.Parallel()
	route := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0102000A	0003	0	0	0	00000000	0	0	0
eth0	0002000A	00000000	0001	0	0	0	00FFFFFF	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
tun0	0000000A	00000000	0001	0	0	0	000000FF	0	0	0
bad	0000000A	00000000	0001	0	0	0	FF00FFFF	0	0	0
`
	got := parseRoutes(strings.NewReader(route))
	want := []netip.Prefix{netip.MustParsePrefix("10.0.2.0/24"), netip.MustParsePrefix("172.17.0.0/16"), netip.MustParsePrefix("10.0.0.0/8")}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestHostNetworks: what Choose avoids here has this host's own
// addresses in it.
func TestHostNetworks(t *testing.T) {
	t.Parallel()
	nets := HostNetworks()
	ifas, _ := net.InterfaceAddrs()
	for _, ifa := range ifas {
		p, err := netip.ParsePrefix(ifa.String())
		if err != nil || !p.Addr().Is4() || p.Addr().IsLoopback() {
			continue
		}
		if !slices.ContainsFunc(nets, func(n netip.Prefix) bool { return n.Contains(p.Addr()) }) {
			t.Errorf("%s not in %v", p, nets)
		}
	}
	if slices.ContainsFunc(nets, func(n netip.Prefix) bool { return n.Bits() == 0 }) {
		t.Errorf("the default route in %v", nets)
	}
	w, _ := Choose(Network{}, nets)
	for _, n := range nets {
		if n.Overlaps(w.Subnet) {
			t.Errorf("chose %s, which overlaps %s", w, n)
		}
	}
}

// TestOtherNetwork runs netd on 10.0.3.0/24: DHCP, DNS, the host alias
// and the forwards follow it; 10.0.2.x is outside it (the policy's), its
// own addresses are refused.
func TestOtherNetwork(t *testing.T) {
	useNet(t, Network{netip.MustParsePrefix("10.0.3.0/24")})
	for name, f := range map[string]func(*testing.T){
		"dhcp": TestDHCP, "dns": TestDNS, "hostalias": TestHostAlias, "forward": TestForward, "ping": TestPing,
	} {
		t.Run(name, f)
	}

	ln := echoTCP(t)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	_, c, l := vm(t, Config{Policy: egress.All(), HostAlias: true,
		Dial: func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
			return dialNet(ctx, network, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port))
		}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The host's own 10.0.2.15 (a host on 10.0.2.0/24): reached in all.
	gc, err := dialGuest(ctx, s, netip.MustParseAddrPort("10.0.2.15:22"))
	if err != nil {
		t.Fatalf("10.0.2.15: %v", err)
	}
	roundTrip(t, gc)
	gc.Close()
	if _, err := dialGuest(ctx, s, netip.MustParseAddrPort("10.0.3.1:22")); err == nil {
		t.Error("reached 10.0.3.1:22")
	}
	l.waitLog(t, "deny tcp 10.0.3.1:22: in the VM's subnet")
}
