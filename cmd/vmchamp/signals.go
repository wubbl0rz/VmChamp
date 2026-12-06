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
	ctx, stopTerm := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	stopAfter := context.AfterFunc(ctx, stopTerm)
	return ctx, func() {
		stopAfter()
		stopTerm()
		stopInt()
	}
}
