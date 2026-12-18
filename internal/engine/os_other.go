//go:build !linux && !darwin

package engine

// Stubs for other systems (os_linux.go, os_darwin.go): they let the rest build.

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// cloneFile: no FICLONE here; copyDisk copies.
func cloneFile(dst, src *os.File) error { return errors.ErrUnsupported }

// pingSocket opens an unprivileged ICMP socket.
func pingSocket() (int, error) {
	return unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
}

// dieWithParent: no Pdeathsig here; the child outlives a killed parent.
func dieWithParent() *syscall.SysProcAttr { return nil }
