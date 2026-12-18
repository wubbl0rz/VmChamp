package netd

import (
	"net/netip"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func hostRoutes() []Route {
	b, err := route.FetchRIB(unix.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		return nil
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, b)
	if err != nil {
		return nil
	}
	var rs []Route
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok {
			continue
		}
		addr := func(i int) netip.Addr {
			if i < len(rm.Addrs) {
				if a, ok := rm.Addrs[i].(*route.Inet4Addr); ok {
					return netip.AddrFrom4(a.IP)
				}
			}
			return netip.Addr{}
		}
		const notMain = unix.RTF_WASCLONED | unix.RTF_LLINFO | unix.RTF_BROADCAST | unix.RTF_MULTICAST
		r := ribRoute{
			dst:     addr(unix.RTAX_DST),
			gateway: addr(unix.RTAX_GATEWAY),
			mask:    addr(unix.RTAX_NETMASK),
			host:    rm.Flags&unix.RTF_HOST != 0,
			skip:    rm.Flags&unix.RTF_UP == 0 || rm.Flags&notMain != 0,
		}
		if rt, ok := ribRouteOf(r); ok {
			rs = append(rs, rt)
		}
	}
	return rs
}
