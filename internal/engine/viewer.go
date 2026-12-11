package engine

// The VNC viewer of vmchamp start --desktop. A stub until the embedded
// viewer bundle (tab viewer) replaces this file's body: same signatures.

import (
	"errors"
	"os"
	"os/exec"
)

// viewerHint says how to get a viewer.
const viewerHint = "no VNC viewer: install TigerVNC's vncviewer (apt install tigervnc-viewer, dnf install tigervnc, pacman -S tigervnc, brew install tiger-vnc) or set VMCHAMP_VNCVIEWER"

// ViewerTool is the VNC viewer to run: VMCHAMP_VNCVIEWER (source env),
// else the host's vncviewer in PATH (source host). Run it as: path
// -SendPrimary=0 /path/to/host.sock.
func ViewerTool() (path, source string, err error) {
	path, source, _, err = LookViewerTool()
	return path, source, err
}

// LookViewerTool is ViewerTool without extracting anything; version is
// "" here.
func LookViewerTool() (path, source, version string, err error) {
	if p := os.Getenv("VMCHAMP_VNCVIEWER"); p != "" {
		return p, "env", "", nil
	}
	if p, err := exec.LookPath("vncviewer"); err == nil {
		return p, "host", "", nil
	}
	return "", "", "", errors.New(viewerHint)
}
