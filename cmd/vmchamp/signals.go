package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// commandContext is the context a command runs with: cancelled by
// Ctrl+C (os.Interrupt), and by SIGTERM or SIGHUP (kill, a closed
// terminal), so that the command cleans up as on Ctrl+C: a build
// removes its build container, a lock is let go. Ctrl+C stays caught
// for the whole command (a prompt reads it); after the first SIGTERM or
// SIGHUP a second one ends the process at once, as without vmchamp
// catching it, so one that hangs in its cleanup can still be killed.
func commandContext() (context.Context, context.CancelFunc) {
	ctx, stopInt := signal.NotifyContext(context.Background(), os.Interrupt)
	ctx, cancel := context.WithCancel(ctx)
	term := make(chan os.Signal, 2)
	signal.Notify(term, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-term:
			// Uncaught again before the context ends, so that a second
			// one, however soon, ends the process; one that came before
			// is sent again, now uncaught.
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

// defaultSignals gives Ctrl+C, SIGTERM and SIGHUP their default action
// back, which commandContext caught: for a command that has nothing to
// clean up and blocks where its context cannot reach (the tap client in
// a read of stdin), so that systemd's SIGTERM at a container's shutdown
// ends it at once instead of after its stop timeout.
func defaultSignals() {
	signal.Reset(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
