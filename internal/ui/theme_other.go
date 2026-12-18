//go:build !linux && !darwin

package ui

import "time"

// isTerminal: Linux and macOS only for now; elsewhere theme auto never
// asks the terminal (dark).
func isTerminal(int) bool { return false }

func queryTerminal(int, int, time.Duration) []byte { return nil }
