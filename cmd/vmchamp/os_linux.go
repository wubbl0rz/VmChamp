package main

import "syscall"

// dupTo makes fd a copy of old (not close-on-exec).
func dupTo(old, fd int) error { return syscall.Dup3(old, fd, 0) }
