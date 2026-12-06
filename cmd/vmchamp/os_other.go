//go:build !linux

package main

import "syscall"

// dupTo makes fd a copy of old (not close-on-exec).
func dupTo(old, fd int) error { return syscall.Dup2(old, fd) }
