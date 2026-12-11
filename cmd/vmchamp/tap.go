package main

// vmchamp internal tap is a container's tap client (netd.RunTap). The
// host's `vmchamp internal netd --container` runs it inside the container
// from the read-only boot volume, via the engine's exec.

import (
	"context"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// runTap passes frames on stdin and stdout.
func runTap(_ context.Context, args []string) error {
	// Nothing to clean up and RunTap blocks in reads, so SIGTERM must end
	// it at once.
	defaultSignals()
	fl := newFlags("internal tap")
	network := fl.String("network", netd.Default.String(), "netd's network, an IPv4 /24")
	mtu := fl.Int("mtu", netd.MTU, "tap0's MTU")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	w, err := netd.ParseNetwork(*network)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	return netd.RunTap(os.Stdin, os.Stdout, w, *mtu)
}
