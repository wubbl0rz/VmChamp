package engine

// The host's OS-specific calls of the engine (os_darwin.go: on macOS).

import (
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 108

// cloneFile makes dst a copy-on-write clone of src (FICLONE).
func cloneFile(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}

// pingSocket opens an unprivileged ICMP socket.
func pingSocket() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
}

// dieWithParent has a child killed when this process ends.
func dieWithParent() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// osUserRunDir is logind's runtime dir of the user.
func osUserRunDir() string { return "/run/user/" + strconv.Itoa(os.Getuid()) }

// osMakeUserRunDir: logind makes it.
func osMakeUserRunDir(string) {}
