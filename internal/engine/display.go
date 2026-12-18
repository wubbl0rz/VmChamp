package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DesktopFeature is the feature that gives a machine its desktop.
const DesktopFeature = "desktop"

// hasFeature says whether the machine of labels was made with feature f.
func hasFeature(labels map[string]string, f string) bool {
	return slices.Contains(strings.Split(labels[SettingLabel("features")], ","), f)
}

// displaySock is the display socket in a vm's runtime dir (VMSpec.Display).
const displaySock = "display.sock"

// Display sizes at boot, in pixels: those of the desktop's Xvnc. The
// viewer asks for its window's size then.
const displayW, displayH = 1600, 900

// DisplaySocket is the display socket of the running vm machine name
// (the engine's, project.VM), ""
// when it has none (no screen: Linux, a container, no desktop feature).
func DisplaySocket(name string) string {
	if !vmScreens {
		return ""
	}
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return ""
	}
	p := filepath.Join(run, displaySock)
	if fi, err := os.Lstat(p); err != nil || fi.Mode().Type() != os.ModeSocket {
		return ""
	}
	return p
}
