package main

import (
	"net/netip"
	"os"
)

// hostGateways is the gateways of the host's default routes
// (/proc/net/route).
func hostGateways() []netip.Addr {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseGateways(f)
}
