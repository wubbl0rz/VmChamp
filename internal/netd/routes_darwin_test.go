package netd

import (
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func TestParseRIB(t *testing.T) {
	in4 := func(s string) route.Addr { return &route.Inet4Addr{IP: netip.MustParseAddr(s).As4()} }
	m := func(flags int, dst, gw, mask string) *route.RouteMessage {
		as := make([]route.Addr, unix.RTAX_MAX)
		as[unix.RTAX_DST] = in4(dst)
		if gw != "" {
			as[unix.RTAX_GATEWAY] = in4(gw)
		}
		if mask != "" {
			as[unix.RTAX_NETMASK] = in4(mask)
		}
		return &route.RouteMessage{Flags: unix.RTF_UP | flags, Addrs: as}
	}
	dst, gws := parseRIB([]route.Message{
		m(unix.RTF_GATEWAY, "0.0.0.0", "192.168.1.1", "0.0.0.0"),
		m(unix.RTF_GATEWAY, "0.0.0.0", "10.9.0.1", ""),
		m(0, "192.168.1.0", "", "255.255.255.0"),
		m(unix.RTF_GATEWAY, "10.0.0.0", "10.9.0.1", "255.0.0.0"),
		m(unix.RTF_HOST|unix.RTF_GATEWAY, "100.64.0.7", "10.9.0.1", ""),
		m(unix.RTF_HOST|unix.RTF_WASCLONED, "1.1.1.1", "", ""),
		m(unix.RTF_HOST|unix.RTF_LLINFO, "192.168.1.9", "", ""),
		m(unix.RTF_MULTICAST, "224.0.0.0", "", "240.0.0.0"),
		m(0, "127.0.0.0", "", "255.0.0.0"),
		&route.InterfaceMessage{},
		&route.RouteMessage{Flags: unix.RTF_UP},
	})
	var got []string
	for i, p := range dst {
		s := p.String()
		if gws[i].IsValid() {
			s += " " + gws[i].String()
		}
		got = append(got, s)
	}
	want := []string{"0.0.0.0/0 192.168.1.1", "0.0.0.0/0 10.9.0.1", "192.168.1.0/24", "10.0.0.0/8 10.9.0.1", "100.64.0.7/32 10.9.0.1"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestHostRoutes(t *testing.T) {
	for _, p := range hostRoutes() {
		if p.Bits() == 0 || !p.Addr().Is4() {
			t.Errorf("route %s", p)
		}
	}
	t.Logf("%d routes, %d gateways", len(hostRoutes()), len(HostGateways()))
}
