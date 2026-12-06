package netd

import (
	"context"
	"net"
	"net/netip"
)

// Policy decides which destinations the guest may reach. proto is "tcp",
// "udp" or "icmp"; the port of an icmp destination is 0. An
// egress.Policy is one: egress.Internet() for internet, egress.All() for
// all, an *egress.Filter for filtered (then netd also serves its own
// DNS and peeks at flows' names, filter.go).
type Policy interface {
	VetAddr(ap netip.AddrPort, proto string) error
}

// Dialer opens a host connection to a vetted destination.
type Dialer func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error)

func dialNet(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, ap.String())
}
