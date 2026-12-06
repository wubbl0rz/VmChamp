package check

import "golang.org/x/sys/unix"

// mediaDirs are where removable drives are mounted (goneCheck.media).
var mediaDirs = []string{"/media", "/run/media", "/mnt"}

// encrypted tells whether path is in a folder fscrypt encrypts, which
// shows other names while it is locked.
func encrypted(path string) bool {
	var stx unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BASIC_STATS, &stx) != nil {
		return false
	}
	return stx.Attributes_mask&unix.STATX_ATTR_ENCRYPTED != 0 && stx.Attributes&unix.STATX_ATTR_ENCRYPTED != 0
}
