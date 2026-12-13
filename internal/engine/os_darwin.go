package engine

// The host's OS-specific calls of the engine on macOS (os_linux.go).

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 104

// cloneFile makes dst a copy-on-write clone of src (APFS). clonefile(2)
// only makes new files: the clone takes dst's name, so dst, still open, is
// the file that had it before. On an error dst is as it was.
func cloneFile(dst, src *os.File) error {
	fi, err := dst.Stat()
	if err != nil {
		return err
	}
	tmp := dst.Name() + ".clone"
	os.Remove(tmp)
	if err := unix.Fclonefileat(int(src.Fd()), unix.AT_FDCWD, tmp, unix.CLONE_NOFOLLOW|unix.CLONE_NOOWNERCOPY); err != nil {
		return err
	}
	// The clone has src's mode.
	if err = os.Chmod(tmp, fi.Mode().Perm()); err == nil {
		err = os.Rename(tmp, dst.Name())
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// pingSocket opens an unprivileged ICMP socket.
func pingSocket() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
}

// dieWithParent: no Pdeathsig here; the child outlives a killed parent.
func dieWithParent() *syscall.SysProcAttr { return nil }
