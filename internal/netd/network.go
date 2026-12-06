package netd

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Network is the guest network of one machine: an IPv4 /24 whose .1 is
// netd (gateway, DNS, DHCP), .15 the guest, .254 the host's 127.0.0.1
// (with Config.HostAlias). Each netd has its own: nothing of it is on
// the host, so machines may share one.
type Network struct{ Subnet netip.Prefix }

// Default is QEMU's user network, the network unless it clashes with the
// host's (Choose).
var Default = Network{Subnet: netip.MustParsePrefix("10.0.2.0/24")}

// Candidates are the networks Choose tries, in order. Default first;
// then the /24s after it (a host inside a vmchamp machine or behind
// VirtualBox's NAT is on 10.0.2.0/24, VirtualBox's further NAT adapters
// on 10.0.3 and 10.0.4); then two of 172.16.0.0/16 for a host that routes
// all of 10.0.0.0/8 (a VPN). Left out on purpose: Docker's default
// pools (172.17–172.31.0.0/16, 192.168.0.0/16), Podman's (10.88.0.0/16,
// 10.89.0.0/16), home LANs and libvirt/VirtualBox host-only nets
// (192.168.x), Kubernetes' usual pods and services (10.42, 10.43, 10.96,
// 10.244), CGNAT and Tailscale (100.64.0.0/10): a network made on the
// host later is not seen.
var Candidates = []Network{
	Default,
	{netip.MustParsePrefix("10.0.3.0/24")},
	{netip.MustParsePrefix("10.0.4.0/24")},
	{netip.MustParsePrefix("10.0.5.0/24")},
	{netip.MustParsePrefix("172.16.2.0/24")},
	{netip.MustParsePrefix("172.16.3.0/24")},
}

// ParseNetwork parses an IPv4 /24 as 10.0.3.0/24.
func ParseNetwork(s string) (Network, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil || !p.Addr().Is4() || p.Bits() != 24 || p.Masked() != p {
		return Network{}, fmt.Errorf("network %q: want an IPv4 /24, as 10.0.3.0/24", s)
	}
	return Network{p}, nil
}

func (w Network) String() string { return w.Subnet.String() }

// Valid tells whether w is a network (not the zero Network).
func (w Network) Valid() bool { return w.Subnet.IsValid() }

// Or is w, Default if w is the zero Network.
func (w Network) Or() Network {
	if w.Valid() {
		return w
	}
	return Default
}

func (w Network) host(b byte) netip.Addr {
	a := w.Or().Subnet.Addr().As4()
	a[3] = b
	return netip.AddrFrom4(a)
}

// Gateway is netd: the guest's router, DNS and DHCP server.
func (w Network) Gateway() netip.Addr { return w.host(1) }

// Guest is the guest's address.
func (w Network) Guest() netip.Addr { return w.host(15) }

// HostAlias reaches the host's 127.0.0.1 (Config.HostAlias).
func (w Network) HostAlias() netip.Addr { return w.host(254) }

// Broadcast is the subnet's broadcast address.
func (w Network) Broadcast() netip.Addr { return w.host(255) }

// Contains tells whether a is in w.
func (w Network) Contains(a netip.Addr) bool { return w.Or().Subnet.Contains(a) }

// Choose is the network for a machine on a host with the networks
// taken (HostNetworks): prev (its network so far) if that is valid and
// overlaps none of them, so that it stays across starts, else the first
// of Candidates that overlaps none; ok false if all do (Default then).
func Choose(prev Network, taken []netip.Prefix) (_ Network, ok bool) {
	free := func(w Network) bool {
		return !slices.ContainsFunc(taken, func(p netip.Prefix) bool { return p.Overlaps(w.Subnet) })
	}
	if prev.Valid() && free(prev) {
		return prev, true
	}
	for _, w := range Candidates {
		if free(w) {
			return w, true
		}
	}
	return Default, false
}

// HostNetworks are the host's IPv4 networks: those of its interfaces'
// addresses but loopback, and the destinations of its routes
// (/proc/net/route, main table) but the default route.
func HostNetworks() []netip.Prefix {
	var ps []netip.Prefix
	ifas, _ := net.InterfaceAddrs()
	for _, ifa := range ifas {
		if p, err := netip.ParsePrefix(ifa.String()); err == nil {
			if a := p.Addr().Unmap(); a.Is4() && !a.IsLoopback() {
				ps = append(ps, netip.PrefixFrom(a, p.Bits()).Masked())
			}
		}
	}
	if f, err := os.Open("/proc/net/route"); err == nil {
		defer f.Close()
		ps = append(ps, parseRoutes(f)...)
	}
	slices.SortFunc(ps, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	return slices.Compact(ps)
}

// parseRoutes is the destinations of a /proc/net/route but the default
// route.
func parseRoutes(r io.Reader) []netip.Prefix {
	var ps []netip.Prefix
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 {
			continue
		}
		d, err1 := strconv.ParseUint(f[1], 16, 32)
		m, err2 := strconv.ParseUint(f[7], 16, 32)
		if err1 != nil || err2 != nil || m == 0 {
			continue // the header, the default route
		}
		// Little-endian: the kernel's u32 as printed with %08X.
		le := func(v uint64) [4]byte { return [4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }
		mask := le(m)
		bits, size := net.IPMask(mask[:]).Size()
		if size == 0 {
			continue // not a prefix mask
		}
		ps = append(ps, netip.PrefixFrom(netip.AddrFrom4(le(d)), bits).Masked())
	}
	return ps
}
