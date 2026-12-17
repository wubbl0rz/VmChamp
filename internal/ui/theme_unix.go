//go:build linux || darwin

package ui

import (
	"time"

	"golang.org/x/sys/unix"
)

// isTerminal tells whether fd is a terminal (not only a character
// device: /dev/null is one too).
func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, getTermios)
	return err == nil
}

// queryTerminal writes bgQuery to out and returns what the terminal
// answers on in within timeout, until the DA1 answer ends it. in is in
// raw mode meanwhile (no echo, no line editing) and gets its mode back
// in any case.
func queryTerminal(in, out int, timeout time.Duration) []byte {
	old, err := unix.IoctlGetTermios(in, getTermios)
	if err != nil {
		return nil
	}
	raw := *old
	raw.Lflag &^= unix.ICANON | unix.ECHO
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 0, 0
	if err := unix.IoctlSetTermios(in, setTermios, &raw); err != nil {
		return nil
	}
	defer unix.IoctlSetTermios(in, setTermios, old)
	if _, err := unix.Write(out, []byte(bgQuery)); err != nil {
		return nil
	}
	deadline := time.Now().Add(timeout)
	var b []byte
	buf := make([]byte, 256)
	for !da1Done(b) {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		fds := []unix.PollFd{{Fd: int32(in), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(left/time.Millisecond)+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
		n, err = unix.Read(in, buf)
		if n > 0 {
			b = append(b, buf[:n]...)
		} else if err != unix.EINTR && err != unix.EAGAIN {
			break
		}
	}
	return b
}
