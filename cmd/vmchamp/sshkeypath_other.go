//go:build !linux

package main

// ownedPath checks nothing here yet (the macOS port).
func ownedPath(real string) error { return nil }
