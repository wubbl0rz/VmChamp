package egress

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestSpecial(t *testing.T) {
	for a, bad := range map[string]bool{
		"127.0.0.1": true, "10.0.0.1": true, "172.16.0.1": true, "192.168.1.1": true,
		"169.254.1.1": true, "224.0.0.1": true, "0.0.0.0": true, "0.1.2.3": true,
		"100.64.0.1": true, "192.0.0.8": true, "198.18.0.1": true, "240.0.0.1": true,
		"255.255.255.255": true, "::1": true, "::": true, "fc00::1": true, "fd00::1": true,
		"fe80::1": true, "fe80::1%eth0": true, "ff02::1": true, "64:ff9b::a00:1": true,
		"2002:a00:1::": true, "::ffff:10.0.0.1": true, "::ffff:127.0.0.1": true,
		"64:ff9b::808:808": false, "2002:808:808::": false, "::ffff:8.8.8.8": false,
		"8.8.8.8": false, "140.82.112.3": false, "2606:4700::1111": false,
		"192.0.2.1": true, "198.51.100.200": true, "203.0.113.7": true, "2001:db8::1": true,
		"192.0.3.1": false, "198.51.101.1": false, "203.0.114.1": false, "2001:db9::1": false,
		"64:ff9b::c000:201": true, "::ffff:203.0.113.1": true,
		// NAT64's local-use prefix, whatever it embeds; next to it, out.
		"64:ff9b:1::808:808": true, "64:ff9b:1:ffff:ffff::1": true, "64:ff9b:2::808:808": false,
	} {
		if got := Special(mustAddr(a)) != ""; got != bad {
			t.Errorf("Special(%s) = %v, want %v", a, got, bad)
		}
	}
	if r := Special(mustAddr("::ffff:192.168.1.1")); r != "a private address" {
		t.Errorf("mapped: %q", r)
	}
	for _, a := range []string{"192.0.2.1", "198.51.100.1", "203.0.113.255", "2001:db8:ffff::1"} {
		if r := Special(mustAddr(a)); r != "a documentation address" {
			t.Errorf("documentation %s: %q", a, r)
		}
	}
	if r := Special(mustAddr("64:ff9b::a00:1")); r != "embedding 10.0.0.1, a private address" {
		t.Errorf("nat64: %q", r)
	}
}

func isDenied(err error) bool {
	var d Denied
	return errors.As(err, &d)
}

func TestInternet(t *testing.T) {
	p := &internet{addrs: func() ([]netip.Addr, error) {
		return []netip.Addr{mustAddr("198.20.0.7"), mustAddr("10.0.0.2")}, nil
	}}
	for hp, want := range map[string]bool{
		"8.8.8.8:443":            true,
		"[2606:4700::1111]:443":  true,
		"10.1.2.3:22":            false, // private
		"172.16.0.1:80":          false,
		"192.168.1.1:80":         false,
		"100.64.0.1:80":          false, // CGNAT
		"127.0.0.1:80":           false,
		"[::1]:80":               false,
		"[fd00::1]:80":           false,
		"[::ffff:10.0.0.1]:80":   false,
		"[64:ff9b::a00:1]:80":    false,
		"[2002:c0a8:101::]:80":   false,
		"169.254.169.254:80":     false,
		"192.0.2.1:53":           false, // documentation (checkNoLAN's canary)
		"198.51.100.1:443":       false,
		"203.0.113.1:443":        false,
		"[2001:db8::1]:443":      false,
		"198.20.0.7:22":          false, // the host's own
		"[64:ff9b::808:808]:443": true,
	} {
		err := p.VetAddr(netip.MustParseAddrPort(hp), "tcp")
		if (err == nil) != want || err != nil && !isDenied(err) {
			t.Errorf("%s: %v, want allowed %v", hp, err, want)
		}
	}
	if err := p.VetAddr(netip.MustParseAddrPort("198.20.0.7:22"), "tcp"); err == nil || err.Error() != "198.20.0.7 is an address of this host" {
		t.Errorf("host address: %v", err)
	}
	for ap, want := range map[string]bool{"8.8.8.8:53": true, "10.0.0.2:53": false, "100.64.1.1:53": false, "198.20.0.7:53": false} {
		for _, proto := range []string{"tcp", "udp", "icmp"} {
			err := p.VetAddr(netip.MustParseAddrPort(ap), proto)
			if (err == nil) != want || err != nil && !isDenied(err) {
				t.Errorf("%s %s: %v, want allowed %v", proto, ap, err, want)
			}
		}
	}

	// The host's addresses not known: nothing.
	p = &internet{addrs: func() ([]netip.Addr, error) { return nil, errors.New("no netlink") }}
	if err := p.VetAddr(netip.MustParseAddrPort("8.8.8.8:53"), "udp"); !isDenied(err) {
		t.Errorf("unknown host addresses: %v", err)
	}

	// The real policy refuses the real host's addresses.
	real := Internet()
	for _, a := range HostAddrs() {
		if err := real.VetAddr(netip.AddrPortFrom(a, 22), "tcp"); err == nil {
			t.Errorf("host address %s allowed", a)
		}
	}
}

func TestInternetHostAddrsKept(t *testing.T) {
	old := hostEvery
	hostEvery = time.Hour
	defer func() { hostEvery = old }()
	n := 0
	p := &internet{addrs: func() ([]netip.Addr, error) { n++; return nil, nil }}
	for range 3 {
		p.VetAddr(netip.MustParseAddrPort("8.8.8.8:53"), "udp")
	}
	if n != 1 {
		t.Errorf("listed %d times", n)
	}
}

func TestAll(t *testing.T) {
	for _, proto := range []string{"tcp", "udp", "icmp"} {
		if err := All().VetAddr(netip.MustParseAddrPort("127.0.0.1:22"), proto); err != nil {
			t.Errorf("%s: %v", proto, err)
		}
	}
	if err := All().VetAddr(netip.MustParseAddrPort("127.0.0.1:22"), "sctp"); err == nil {
		t.Error("unknown protocol allowed")
	}
}
