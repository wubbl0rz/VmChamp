//go:build !linux

package ui

import "time"

// isTerminal: Linux only for now; elsewhere theme auto never asks the
// terminal (dark).
func isTerminal(int) bool { return false }

func queryTerminal(int, int, time.Duration) []byte { return nil }
