package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// commandContext is cancelled by Ctrl+C, SIGTERM or SIGHUP, so the
// command cleans up (build containers, locks) on kill or a closed
// terminal too. Ctrl+C stays caught (prompts read it); a second SIGTERM
// or SIGHUP kills at once, so a hung cleanup can still be killed.
func commandContext() (context.Context, context.CancelFunc) {
	ctx, stopInt := signal.NotifyContext(context.Background(), os.Interrupt)
	ctx, cancel := context.WithCancel(ctx)
	term := make(chan os.Signal, 2)
	signal.Notify(term, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-term:
			// Uncatch before cancelling so a second signal, however soon, kills;
			// one that already arrived is re-sent.
			signal.Stop(term)
			select {
			case sig := <-term:
				syscall.Kill(os.Getpid(), sig.(syscall.Signal))
			default:
			}
			cancel()
		case <-ctx.Done():
			signal.Stop(term)
		}
	}()
	return ctx, func() {
		signal.Stop(term)
		cancel()
		stopInt()
	}
}

// defaultSignals restores the default action of the signals commandContext
// catches, for a command with nothing to clean up that blocks where its
// context cannot reach (the tap client reading stdin): systemd's SIGTERM
// at a container's shutdown then ends it at once, not after the stop timeout.
func defaultSignals() {
	signal.Reset(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
