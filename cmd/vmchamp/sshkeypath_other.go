//go:build !linux && !darwin

package main

// ownedPath checks nothing on other systems.
func ownedPath(real string) error { return nil }
