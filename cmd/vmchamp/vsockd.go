package main

// vmchamp internal vsockd is the vsock device of a vm without a NIC
// (engine.RunVsockd), started before its QEMU.

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// runVsockd restarts vhost-device-vsock whenever it exits, until the
// machine's QEMU ends.
func runVsockd(ctx context.Context, args []string) error {
	fl := newFlags("internal vsockd")
	run := fl.String("run", "", "the runtime dir of the machine")
	bin := fl.String("bin", "", "the vhost-device-vsock to run")
	parseFlags(fl, args)
	if *run == "" || *bin == "" || fl.NArg() != 0 {
		commandError(fl.Name(), "want --run and --bin and no arguments")
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return engine.RunVsockd(ctx, *run, *bin, os.Stdout, os.Stderr)
}
