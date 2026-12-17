package main

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// hostHasDisplay: an X or Wayland display the viewer can open a window
// on (vmchamp-gpuview takes either; XWayland serves a host's vncviewer).
func hostHasDisplay() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// ownedByUser checks that fi is the user's.
func ownedByUser(fi fs.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() {
		return errors.New("not yours")
	}
	return nil
}

// detachedProc runs a process in a session of its own: no terminal, no
// SIGHUP when start's terminal closes.
func detachedProc() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
