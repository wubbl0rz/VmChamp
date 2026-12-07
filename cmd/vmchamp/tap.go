package main

// vmchamp internal tap: the tap client of a container in network mode internet
// (netd.RunTap). Hidden: not in docs, run by the container's `vmchamp
// netd --container` in the machine, from its read-only boot volume,
// through the engine's exec.

import (
	"context"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// runTap is `vmchamp internal tap [--network NET] [--mtu N]`: frames on stdin
// and stdout; a signal ends it at once (defaultSignals).
func runTap(_ context.Context, args []string) error {
	// Nothing to clean up, and RunTap blocks in reads: the container's
	// shutdown (SIGTERM) ends it at once.
	defaultSignals()
	fl := newFlags("internal tap")
	network := fl.String("network", netd.Default.String(), "netd's network, an IPv4 /24")
	mtu := fl.Int("mtu", netd.MTU, "tap0's MTU")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "want no arguments")
	}
	w, err := netd.ParseNetwork(*network)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	return netd.RunTap(os.Stdin, os.Stdout, w, *mtu)
}
