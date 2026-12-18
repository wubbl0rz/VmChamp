package netd

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Route is one of the host's IPv4 routes (main table).
type Route struct {
	Dst     netip.Prefix
	Gateway netip.Addr // invalid or 0.0.0.0 without one
}

// HostRoutes are the host's IPv4 routes: /proc/net/route on Linux, the
// routing table (NET_RT_DUMP) on macOS. Nil if unknown.
func HostRoutes() []Route { return hostRoutes() }

// DefaultGateways are the gateways of the host's default routes, each once.
func DefaultGateways() []netip.Addr { return defaultGateways(HostRoutes()) }

// routeNetworks is the destinations of rs but the default route.
func routeNetworks(rs []Route) []netip.Prefix {
	var ps []netip.Prefix
	for _, r := range rs {
		if r.Dst.Bits() > 0 {
			ps = append(ps, r.Dst)
		}
	}
	return ps
}

// defaultGateways is the gateways of rs' default routes, each once; not
// the zero gateway.
func defaultGateways(rs []Route) []netip.Addr {
	var gws []netip.Addr
	for _, r := range rs {
		if r.Dst.Bits() != 0 || !r.Gateway.Is4() || r.Gateway.IsUnspecified() {
			continue
		}
		if !slices.Contains(gws, r.Gateway) {
			gws = append(gws, r.Gateway)
		}
	}
	return gws
}

// parseProcRoutes is the routes of a /proc/net/route.
func parseProcRoutes(r io.Reader) []Route {
	var rs []Route
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 {
			continue
		}
		d, err1 := strconv.ParseUint(f[1], 16, 32)
		m, err2 := strconv.ParseUint(f[7], 16, 32)
		if err1 != nil || err2 != nil || (m == 0 && d != 0) {
			continue // the header
		}
		// Little-endian: the kernel's u32 as printed with %08X.
		le := func(v uint64) [4]byte { return [4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }
		mask := le(m)
		bits, size := net.IPMask(mask[:]).Size()
		if size == 0 {
			continue // not a prefix mask
		}
		rt := Route{Dst: netip.PrefixFrom(netip.AddrFrom4(le(d)), bits).Masked()}
		if g, err := strconv.ParseUint(f[2], 16, 32); err == nil {
			rt.Gateway = netip.AddrFrom4(le(g))
		}
		rs = append(rs, rt)
	}
	return rs
}

// ribRoute is a routing message of a BSD routing socket, its addresses
// as IPv4 (invalid if missing or not IPv4).
type ribRoute struct {
	dst, gateway, mask netip.Addr
	host               bool // RTF_HOST: no mask, a /32
	skip               bool // not up, or an entry the Linux main table lacks (cloned, ARP, broadcast, multicast)
}

// ribRouteOf is r as a Route; false if it is none.
func ribRouteOf(r ribRoute) (Route, bool) {
	if r.skip || !r.dst.Is4() {
		return Route{}, false
	}
	bits := 32
	if !r.host && r.mask.Is4() {
		m := r.mask.As4()
		var size int
		if bits, size = net.IPMask(m[:]).Size(); size == 0 {
			return Route{}, false // not a prefix mask
		}
	}
	rt := Route{Dst: netip.PrefixFrom(r.dst, bits).Masked()}
	if r.gateway.Is4() {
		rt.Gateway = r.gateway
	}
	return rt, true
}
