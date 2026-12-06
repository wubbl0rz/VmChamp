//go:build !linux

package bridge

// Notify tells the user on the host's desktop; only on Linux so far
// (notify_linux.go), here nothing.
func Notify(summary, body string) {}
