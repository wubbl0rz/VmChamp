package main

// vmchamp internal consoled: logs one vm's serial console
// (engine.RunConsoled). Hidden; started before QEMU at each boot.

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// runConsoled is `vmchamp internal consoled --run DIR --log FILE`: it writes
// the console socket of DIR's qemu to FILE, capped, until that qemu ends.
func runConsoled(ctx context.Context, args []string) error {
	fl := newFlags("internal consoled")
	run := fl.String("run", "", "the runtime dir of the machine")
	log := fl.String("log", "", "the console log")
	parseFlags(fl, args)
	if *run == "" || *log == "" || fl.NArg() != 0 {
		commandError(fl.Name(), "want --run and --log and no arguments")
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return engine.RunConsoled(ctx, *run, *log)
}
