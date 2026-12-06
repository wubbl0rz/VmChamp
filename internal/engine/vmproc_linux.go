package engine

import (
	"time"

	"golang.org/x/sys/unix"
)

// openProc opens pid if it still is the helper of pidfile name in the
// runtime dir dir (helperIs).
func openProc(pid int, name, dir string) (*vmProc, bool) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, false
	}
	if !helperIs(pid, name, dir) { // checked after the open: fd is this process
		unix.Close(fd)
		return nil, false
	}
	return &vmProc{pid, fd}, true
}

func (p *vmProc) close() { unix.Close(p.fd) }

func (p *vmProc) signal(sig unix.Signal) { unix.PidfdSendSignal(p.fd, sig, nil, 0) }

// wait tells whether the process ended within d. For a child, ended means
// a zombie: the caller reaps it.
func (p *vmProc) wait(d time.Duration) bool {
	end := time.Now().Add(d)
	for {
		ms := int(time.Until(end).Milliseconds())
		if ms < 0 {
			ms = 0
		}
		fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false
		}
		return n > 0
	}
}
