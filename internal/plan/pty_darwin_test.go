package plan

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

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
