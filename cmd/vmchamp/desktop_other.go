//go:build !linux

package main

import (
	"io/fs"
	"syscall"
)

// hostHasDisplay: assumed elsewhere (a macOS viewer needs no DISPLAY).
func hostHasDisplay() bool { return true }

// ownedByUser: not checked elsewhere yet.
func ownedByUser(fs.FileInfo) error { return nil }

func detachedProc() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
