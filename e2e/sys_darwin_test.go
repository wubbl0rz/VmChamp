//go:build e2e

package e2e

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// testCloexec: no SOCK_CLOEXEC in socket types here.
const testCloexec = 0

// ptsUnlock unlocks the pty master fd and names its slave (grantpt,
// unlockpt, ptsname).
func ptsUnlock(fd int) (string, error) {
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return "", err
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return "", err
	}
	var name [128]byte
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); e != 0 {
		return "", e
	}
	return unix.ByteSliceToString(name[:]), nil
}

// statCtime is st's ctime in nanoseconds.
func statCtime(st *syscall.Stat_t) int64 { return st.Ctimespec.Nano() }
