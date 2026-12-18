package main

import (
	"os"
	"syscall"
)

// hostHasDisplay: an X or Wayland display the viewer can open a window
// on (vmchamp-gpuview takes either; XWayland serves a host's vncviewer).
func hostHasDisplay() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// detachedProc runs a process in a session of its own: no terminal, no
// SIGHUP when start's terminal closes.
func detachedProc() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
