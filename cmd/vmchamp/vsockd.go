package main

// vmchamp internal vsockd: the vsock device of one vm machine without a NIC
// (engine.RunVsockd). Hidden: not in docs, started per machine before its
// QEMU.

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// runVsockd is `vmchamp internal vsockd --run DIR --bin PATH`: it runs the
// vhost-device-vsock PATH for the machine with runtime dir DIR, again
// whenever it ends, until the machine's qemu ends. Its log and
// vhost-device-vsock's output go to stdout and stderr (vsockd.log).
func runVsockd(ctx context.Context, args []string) error {
	fl := newFlags("internal vsockd")
	run := fl.String("run", "", "the machine's runtime dir")
	bin := fl.String("bin", "", "the vhost-device-vsock to run")
	parseFlags(fl, args)
	if *run == "" || *bin == "" || fl.NArg() != 0 {
		commandError(fl.Name(), "want --run and --bin and no arguments")
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return engine.RunVsockd(ctx, *run, *bin, os.Stdout, os.Stderr)
}
