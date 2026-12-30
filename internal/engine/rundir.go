package engine

import "path/filepath"

// darwinRunDir is the user's runtime dir on macOS: in ~/Library/Caches (not
// cleaned by the system, unlike $TMPDIR and /tmp), short enough for socket
// paths (sun_path has 104 bytes there: names of up to 23 characters). Unlike
// /run/user it outlives a reboot: pidfiles are checked by who runs
// (hostproc), stale sockets are removed before a listen.
func darwinRunDir(home string) string {
	return filepath.Join(home, "Library", "Caches", "vmchamp-run")
}
