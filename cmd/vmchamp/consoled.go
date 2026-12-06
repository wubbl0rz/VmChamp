package main

// vmchamp internal consoled: the serial console log of one vm machine
// (engine.RunConsoled). Hidden: not in docs, started per boot before its
// QEMU.

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// runConsoled is `vmchamp internal consoled --run DIR --log FILE`: it writes what
// the qemu of the runtime dir DIR sends to its console socket to FILE,
// capped, until that qemu ends.
func runConsoled(ctx context.Context, args []string) error {
	fl := newFlags("internal consoled")
	run := fl.String("run", "", "the machine's runtime dir")
	log := fl.String("log", "", "the console log")
	parseFlags(fl, args)
	if *run == "" || *log == "" || fl.NArg() != 0 {
		commandError(fl.Name(), "want --run and --log and no arguments")
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return engine.RunConsoled(ctx, *run, *log)
}
