//go:build linux || darwin

package fork

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// FreeBytes is the room for an unprivileged user on the filesystem of
// dir (or of its nearest parent that is there); 0: unknown.
func FreeBytes(dir string) int64 {
	for {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err == nil {
			return int64(st.Bavail) * int64(st.Bsize)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return 0
		}
		dir = up
	}
}

// SameFS tells whether a and b (there both) are on one filesystem.
func SameFS(a, b string) bool {
	var sa, sb unix.Stat_t
	return unix.Stat(a, &sa) == nil && unix.Stat(b, &sb) == nil && sa.Dev == sb.Dev
}
