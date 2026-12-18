//go:build !linux

package main

import "syscall"

// hostHasDisplay: assumed elsewhere (a macOS viewer needs no DISPLAY).
func hostHasDisplay() bool { return true }

func detachedProc() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
