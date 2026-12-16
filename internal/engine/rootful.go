package engine

import "runtime"

// hostOS is the GOOS of the host vmchamp runs on; a var for tests.
var hostOS = runtime.GOOS

// rootIsHostRoot tells whether root in a container machine on a rootful
// engine writes /work and the home as root on a host of goos. On macOS
// every engine (Colima, OrbStack, Docker Desktop) runs in a VM whose
// file sharing writes all files, root's too, as the host user.
func rootIsHostRoot(goos string) bool { return goos != "darwin" }
