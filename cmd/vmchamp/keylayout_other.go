//go:build !darwin

package main

// hostKeyboardLayout: only macOS's vm machines have a screen of their own.
func hostKeyboardLayout() string { return "" }
