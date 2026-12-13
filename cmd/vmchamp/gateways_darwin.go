package main

import (
	"net/netip"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// hostGateways is the gateways of the host's default routes.
func hostGateways() []netip.Addr { return netd.HostGateways() }
