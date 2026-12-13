package netd

import (
	"net"
	"net/netip"
	"slices"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// hostRouteTable is the host's IPv4 routes: each one's destination, and
// its gateway's address if it goes over one. Left out are entries the
// kernel made itself: cloned ones (a host it talks to), neighbours (ARP),
// loopback, multicast and broadcast.
func hostRouteTable() (dst []netip.Prefix, gws []netip.Addr) {
	rib, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return nil, nil
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil, nil
	}
	return parseRIB(msgs)
}

func parseRIB(msgs []route.Message) (dst []netip.Prefix, gws []netip.Addr) {
	inet4 := func(m *route.RouteMessage, i int) (netip.Addr, bool) {
		if i >= len(m.Addrs) {
			return netip.Addr{}, false
		}
		a, ok := m.Addrs[i].(*route.Inet4Addr)
		if !ok {
			return netip.Addr{}, false
		}
		return netip.AddrFrom4(a.IP), true
	}
	for _, msg := range msgs {
		m, ok := msg.(*route.RouteMessage)
		if !ok || m.Flags&unix.RTF_UP == 0 || m.Flags&(unix.RTF_WASCLONED|unix.RTF_LLINFO|unix.RTF_MULTICAST|unix.RTF_BROADCAST) != 0 {
			continue
		}
		d, ok := inet4(m, unix.RTAX_DST)
		if !ok || d.IsLoopback() || d.IsMulticast() || d == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
			continue
		}
		bits := 32
		if m.Flags&unix.RTF_HOST == 0 {
			var b [4]byte // no mask: the default route
			if mask, ok := inet4(m, unix.RTAX_NETMASK); ok {
				b = mask.As4()
			}
			n, size := net.IPMask(b[:]).Size()
			if size == 0 {
				continue // not a prefix mask
			}
			bits = n
		}
		g, ok := inet4(m, unix.RTAX_GATEWAY)
		if !ok || m.Flags&unix.RTF_GATEWAY == 0 {
			g = netip.Addr{}
		}
		dst, gws = append(dst, netip.PrefixFrom(d, bits).Masked()), append(gws, g)
	}
	return dst, gws
}

// hostRoutes is the destinations of the host's IPv4 routes but the default
// route.
func hostRoutes() []netip.Prefix {
	dst, _ := hostRouteTable()
	return slices.DeleteFunc(dst, func(p netip.Prefix) bool { return p.Bits() == 0 })
}

// HostGateways is the gateways of the host's IPv4 default routes.
func HostGateways() []netip.Addr {
	dst, gws := hostRouteTable()
	var out []netip.Addr
	for i, p := range dst {
		if g := gws[i]; p.Bits() == 0 && g.IsValid() && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}
