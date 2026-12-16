//go:build !linux && !darwin

package hostproc

import (
	"time"

	"golang.org/x/sys/unix"
)

// Other OSes: nothing is known, so no helper is ever found running.

func UID(pid int) (int, bool)             { return 0, false }
func Cmdline(pid int) ([]byte, error)     { return nil, ErrUnsupported }
func Exe(pid int) (string, error)         { return "", ErrUnsupported }
func StartTime(pid int) (uint64, bool)    { return 0, false }
func Stopped(pid int) bool                { return false }
func Each(note func(string)) error        { return ErrUnsupported }
func Open(pid int) (*Proc, error)         { return nil, ErrUnsupported }
func (p *Proc) Close()                    {}
func (p *Proc) Signal(sig unix.Signal)    { unix.Kill(p.Pid, sig) }
func (p *Proc) Wait(d time.Duration) bool { return false }

type Proc struct{ Pid int }

// HasOpen can only tell whether pid exists here: a pid reused since passes.
func HasOpen(pid int, path string) bool {
	err := unix.Kill(pid, 0)
	return err == nil || err == unix.EPERM
}
