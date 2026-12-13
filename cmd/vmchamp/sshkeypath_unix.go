//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ownedPath refuses a key file (real: no symlinks) that is not the
// user's, or one with a dir on its way that another user may write to
// (group or others, unless sticky as /tmp is): they could swap it.
func ownedPath(real string) error {
	uid := uint32(os.Getuid())
	var st unix.Stat_t
	if err := unix.Stat(real, &st); err != nil {
		return err
	}
	if st.Uid != uid {
		return fmt.Errorf("%s is not yours", real)
	}
	for d := filepath.Dir(real); ; d = filepath.Dir(d) {
		if err := unix.Stat(d, &st); err != nil {
			return err
		}
		if st.Uid != uid && st.Uid != 0 {
			return fmt.Errorf("%s: %s on its way is another user's", real, d)
		}
		// Group-writable only matters for a group not the user's own.
		groupW := st.Mode&0o020 != 0 && st.Gid != uint32(os.Getgid())
		if (st.Mode&0o002 != 0 || groupW) && st.Mode&unix.S_ISVTX == 0 {
			return fmt.Errorf("%s: others may write to %s on its way", real, d)
		}
		if d == "/" {
			return nil
		}
	}
}
