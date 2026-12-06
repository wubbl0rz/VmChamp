//go:build !linux

package engine

// The host's OS-specific calls of the engine where it is not Linux: the
// vm backend (QEMU+KVM, vsockd, pidfds) is Linux's; these only let the
// rest build and fall back where that is plain.

import (
	"errors"
	"os"
	"syscall"
	"time"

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

// openProc: no pidfds (and no /proc for helperIs) here: no vm helper is
// ever found running.
func openProc(pid int, name, dir string) (*vmProc, bool) { return nil, false }

func (p *vmProc) close() {}

func (p *vmProc) signal(sig unix.Signal) { unix.Kill(p.pid, sig) }

func (p *vmProc) wait(d time.Duration) bool { return false }
