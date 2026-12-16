package engine

import "path/filepath"

// darwinRunDir is the user's runtime dir on macOS: in ~/Library/Caches
// (not cleaned by the system, unlike $TMPDIR and /tmp), short enough for
// socket paths (sun_path has 104 bytes there): for /Users/<name> the
// longest socket is 75 bytes plus the name's length, and runDirMake takes
// names up to 23 characters (it allows for sockNameMax).
// Unlike /run/user it outlives a reboot: pidfiles are checked by who runs
// (hostproc), stale sockets are removed before a listen.
func darwinRunDir(home string) string {
	return filepath.Join(home, "Library", "Caches", "vmchamp-run")
}
