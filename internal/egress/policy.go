package egress

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// reserved are networks not on the internet, beyond what the netip.Addr
// predicates catch.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),
	// NAT64's local-use prefix (RFC 8215): not routed on the internet,
	// and where it embeds the IPv4 address is each network's choice, so
	// it cannot be unpacked as 64:ff9b::/96 is.
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// documentation are the networks set aside for examples (RFC 5737,
// RFC 3849): never routed, so refused at once instead of left to time
// out (checkNoLAN's DNS canary is one).
var documentation = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("2001:db8::/32"),
}

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// Special says what a is if it is not an address on the internet ("a private
// address", …), "" if it is. A mapped, NAT64 or 6to4 address counts as the
// IPv4 address it embeds, too.
func Special(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	switch {
	case a.IsLoopback():
		return "a loopback address"
	case a.IsPrivate():
		return "a private address"
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return "a link-local address"
	case a.IsMulticast():
		return "a multicast address"
	case a.IsUnspecified():
		return "an unspecified address"
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return "a reserved address"
		}
	}
	for _, p := range documentation {
		if p.Contains(a) {
			return "a documentation address"
		}
	}
	var v4 netip.Addr
	b := a.As16()
	switch {
	case nat64.Contains(a):
		v4 = netip.AddrFrom4([4]byte(b[12:16]))
	case sixToFour.Contains(a):
		v4 = netip.AddrFrom4([4]byte(b[2:6]))
	}
	if v4.IsValid() {
		if r := Special(v4); r != "" {
			return fmt.Sprintf("embedding %s, %s", v4, r)
		}
	}
	return ""
}

// HostAddrs are the addresses of the host's interfaces (unmapped, no
// zone); none if they cannot be listed.
func HostAddrs() []netip.Addr {
	a, _ := hostAddrs()
	return a
}

func hostAddrs() ([]netip.Addr, error) {
	ifas, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var addrs []netip.Addr
	for _, ifa := range ifas {
		if p, err := netip.ParsePrefix(ifa.String()); err == nil {
			addrs = append(addrs, p.Addr().Unmap().WithZone(""))
		} else if a, err := netip.ParseAddr(ifa.String()); err == nil {
			addrs = append(addrs, a.Unmap().WithZone(""))
		}
	}
	return addrs, nil
}

// Denied is a refusal of a Policy; other errors are failures.
type Denied string

func (d Denied) Error() string { return string(d) }

// Refusal is a Denied by the rules of network mode filtered, which a
// rule could change: no rule allowed the flow (Rule 0), or rule Rule
// (RuleText) denied it. For the record of blocks (package blocks).
type Refusal struct {
	Denied
	Rule     int    // the deny rule's number; 0: no rule allowed it
	RuleText string // its text
	Name     string // the name the flow carried (TLS, HTTP), if any
	Carried  string // as what: WhatTLS or WhatHTTP ("": none)
	// Names are the names netd's DNS gave the flow's address out for.
	Names []string
}

// Unwrap is the Denied, for errors.As.
func (r *Refusal) Unwrap() error { return r.Denied }

// refusal is a Refusal of msg by r (nil: none allowed it); name is
// the name the flow carried as carried (WhatTLS, WhatHTTP).
func refusal(msg string, r *Rule, name, carried string, names []string) *Refusal {
	if name == "" {
		carried = ""
	}
	f := &Refusal{Denied: Denied(msg), Name: name, Carried: carried, Names: names}
	if r != nil {
		f.Rule, f.RuleText = r.Num, r.Text
	}
	return f
}

// Policy is what a machine may reach.
type Policy interface {
	// VetAddr tells whether ap may be reached by proto: "tcp", "udp" or
	// "icmp" (port ignored). nil: it may; else a Denied.
	VetAddr(ap netip.AddrPort, proto string) error
}

func checkProto(proto string) error {
	switch proto {
	case "tcp", "udp", "icmp":
		return nil
	}
	return fmt.Errorf("unknown protocol %q", proto)
}

// All lets everything through.
func All() Policy { return all{} }

type all struct{}

func (all) VetAddr(_ netip.AddrPort, proto string) error { return checkProto(proto) }

// hostEvery is how long Internet keeps the host's addresses.
var hostEvery = time.Second

// Internet lets through the internet only: no Special address, none of
// HostAddrs. If the host's addresses cannot be listed, nothing.
func Internet() Policy { return &internet{addrs: hostAddrs} }

type internet struct {
	addrs func() ([]netip.Addr, error)

	mu   sync.Mutex
	at   time.Time
	host []netip.Addr
	err  error
}

// LANRefuser is a Policy that keeps the machine from the host and its
// LAN (Internet's): netd's plain DNS then names neither (LV-3, H2).
type LANRefuser interface {
	Policy
	// Refused says why a is refused ("a private address", "an address
	// of this host", ...): "" if it is not.
	Refused(a netip.Addr) string
}

func (p *internet) Refused(a netip.Addr) string { return p.refuse(a.Unmap().WithZone("")) }

func (p *internet) refuse(a netip.Addr) string {
	if r := Special(a); r != "" {
		return r
	}
	return p.hostAddr(a)
}

// hostAddr is why a is refused as one of the host's addresses ("": it
// is not).
func (p *internet) hostAddr(a netip.Addr) string {
	host, err := p.list()
	if err != nil {
		return fmt.Sprintf("unchecked, the host's addresses cannot be listed: %v", err)
	}
	if slices.Contains(host, a) {
		return "an address of this host"
	}
	return ""
}

// list is the host's addresses, read at most once per hostEvery.
func (p *internet) list() ([]netip.Addr, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := time.Now(); p.at.IsZero() || now.Sub(p.at) >= hostEvery {
		p.at = now
		p.host, p.err = p.addrs()
	}
	return p.host, p.err
}

func (p *internet) VetAddr(ap netip.AddrPort, proto string) error {
	if err := checkProto(proto); err != nil {
		return err
	}
	a := ap.Addr().Unmap().WithZone("")
	if r := p.refuse(a); r != "" {
		return Denied(fmt.Sprintf("%s is %s", a, r))
	}
	return nil
}
