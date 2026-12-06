package bridge

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The lock file of a bridge says who holds it, as Lock and SetReady write
// it: its first line the PID, followed by readyMark while it is ready, its
// second sinceKey and when the bridge took the lock (RFC 3339), then a
// line forwardKey "<hostport> <port>" for each forward (SetForwards).
// Read by ReadHolder.

// readyMark follows the PID in the lock file while the bridge is ready.
const readyMark = " ready"

// sinceKey starts the lock file's second line.
const sinceKey = "since "

// forwardKey starts a line of a forward in the lock file.
const forwardKey = "forward "

// Holder is what the lock file says of the bridge that holds it.
type Holder struct {
	PID   int       // 0: none yet (Lock writes it right after taking the lock)
	Ready bool      // vmchamp-open --serve said it is ready (SetReady)
	Since time.Time // when it took the lock; zero if not known
	// Forwards are the bridge's forwards (vmchamp-forward), by host
	// port (SetForwards).
	Forwards []Fwd
}

// String is the holder for a log line: "pid N, since …".
func (h Holder) String() string {
	s := "pid " + strconv.Itoa(h.PID)
	if !h.Since.IsZero() {
		s += ", since " + h.Since.Format(time.RFC3339)
	}
	return s
}

// lines is h as the lock file holds it.
func (h Holder) lines() string {
	s := strconv.Itoa(h.PID)
	if h.Ready {
		s += readyMark
	}
	s += "\n"
	if !h.Since.IsZero() {
		s += sinceKey + h.Since.Format(time.RFC3339) + "\n"
	}
	for _, f := range h.Forwards {
		s += fmt.Sprintf("%s%d %d\n", forwardKey, f.HostPort, f.Port)
	}
	return s
}

// parseHolder reads what holder.lines wrote; an empty text is no PID
// yet.
func parseHolder(text string) (Holder, error) {
	first, rest, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	var h Holder
	if s, ok := strings.CutSuffix(first, strings.TrimSpace(readyMark)); ok {
		h.Ready = true
		first = strings.TrimSpace(s)
	}
	if first == "" {
		return Holder{}, nil
	}
	pid, err := strconv.Atoi(first)
	if err != nil || pid <= 1 {
		return Holder{}, fmt.Errorf("bridge: bad PID %q in the lock file", first)
	}
	h.PID = pid
	for line := range strings.SplitSeq(rest, "\n") {
		if v, ok := strings.CutPrefix(line, sinceKey); ok {
			h.Since, _ = time.Parse(time.RFC3339, strings.TrimSpace(v))
		}
		if v, ok := strings.CutPrefix(line, forwardKey); ok {
			var f Fwd
			if n, _ := fmt.Sscanf(v, "%d %d", &f.HostPort, &f.Port); n == 2 {
				h.Forwards = append(h.Forwards, f)
			}
		}
	}
	return h, nil
}

// ReadHolder reads the lock file at path (whether or not anyone holds
// the lock: see Running).
func ReadHolder(path string) (Holder, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Holder{}, err
	}
	return parseHolder(string(b))
}

// Holding is the bridge that holds the lock at path, for a look that
// must leave it be (vmchamp status): what the file says, if that process
// has the file open (hasOpen). It takes no flock, which a bridge taking
// the lock at that moment would meet as held. ok is false if none holds
// it, or one just starting wrote no PID yet; no file is none.
func Holding(path string) (h Holder, ok bool, err error) {
	h, err = ReadHolder(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Holder{}, false, nil
	} else if err != nil {
		return Holder{}, false, err
	}
	if h.PID == 0 || !hasOpen(h.PID, path) {
		return Holder{}, false, nil
	}
	return h, true, nil
}

// Lock takes the bridge lock at path (an flock, non-blocking) and writes
// the PID and the time into the file. ok is false if another bridge holds
// it.
//
// The flock goes with the process, so a dead bridge never holds it; the
// file is close-on-exec, so an editor the bridge starts does not either.
func Lock(path string) (release func(), ok bool, err error) {
	noop := func() {}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return noop, false, err
	}
	var f *os.File
	for {
		var err error
		if f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err != nil {
			return noop, false, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return noop, false, nil
			}
			return noop, false, err
		}
		if isAt(f, path) {
			break
		}
		// Removed (engine.RemoveLock, as rm does) after it was opened:
		// a lock on it would lock nothing.
		f.Close()
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return noop, false, err
	}
	h := Holder{PID: os.Getpid(), Since: time.Now()}
	if _, err := f.WriteAt([]byte(h.lines()), 0); err != nil {
		f.Close()
		return noop, false, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			// The PID goes before the lock does.
			f.Truncate(0)
			f.Close()
		})
	}, true, nil
}

// isAt tells whether the open f is the file at path still, as
// engine's.
func isAt(f *os.File, path string) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	at, err := os.Stat(path)
	return err == nil && os.SameFile(fi, at)
}

// held tells whether some process holds the flock on the file at path.
func held(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false, nil
}

// Running tells whether a bridge holds the lock at path.
func Running(path string) bool {
	h, err := held(path)
	return err == nil && h
}

// How long Stop waits for the bridge to let go of the lock after SIGTERM
// (stopWait), and then after SIGKILL (killWait).
var stopWait, killWait = 3 * time.Second, 2 * time.Second

// Stop ends the bridge holding the lock at path and waits for it to let
// go: SIGTERM (and SIGCONT, for one that was stopped) to the PID in the
// file, only while the lock is held and only if that process has the
// lock file open (it is the bridge, not a PID used anew); then, if it
// still holds it after stopWait (hung), SIGKILL to it and its ssh (its
// process group, if it leads one). No bridge is no error.
func Stop(path string) error {
	deadline := time.Now().Add(stopWait)
	signaled, killed := false, false
	for {
		h, err := held(path)
		if err != nil {
			return err
		}
		if !h {
			return nil
		}
		// Lock writes the PID right after taking the lock: an empty file
		// is a bridge just starting.
		holder, err := ReadHolder(path)
		if err != nil {
			return err
		}
		pid := holder.PID
		switch {
		case pid == 0:
		case pid == os.Getpid():
			return errors.New("bridge: the lock is held by this process")
		case !signaled:
			if !hasOpen(pid, path) {
				return fmt.Errorf("bridge: process %d holds no lock %s: not stopped", pid, path)
			}
			if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("bridge: stopping %d: %w", pid, err)
			}
			syscall.Kill(pid, syscall.SIGCONT)
			signaled = true
		case !killed && time.Now().After(deadline):
			if !hasOpen(pid, path) {
				return fmt.Errorf("bridge: process %d holds no lock %s: not stopped", pid, path)
			}
			if err := killGroup(pid); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("bridge: killing %d: %w", pid, err)
			}
			killed = true
			deadline = time.Now().Add(killWait)
		}
		if killed && time.Now().After(deadline) {
			return fmt.Errorf("bridge: still running after %s and SIGKILL (lock %s)", stopWait, path)
		}
		if !signaled && time.Now().After(deadline) {
			return fmt.Errorf("bridge: nobody said they hold the lock %s for %s", path, stopWait)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// killGroup sends SIGKILL to pid's process group if pid leads it (a
// bridge started by start does: its own session, its ssh in it; its
// editors are in their own), else to pid only.
func killGroup(pid int) error {
	if pg, err := syscall.Getpgid(pid); err == nil && pg == pid {
		return syscall.Kill(-pid, syscall.SIGKILL)
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

// SetReady marks the bridge holding the lock at path, this process, as
// ready (vmchamp-open --serve said so) or not.
func SetReady(path string, ready bool) error {
	return updateHolder(path, func(h *Holder) { h.Ready = ready })
}

// SetForwards records the forwards of the bridge holding the lock at
// path, this process (vmchamp status shows them).
func SetForwards(path string, fwds []Fwd) error {
	return updateHolder(path, func(h *Holder) { h.Forwards = slices.Clone(fwds) })
}

// updateHolder changes what the lock file at path says of the bridge
// holding it, this process, by change. The PID stays readable
// throughout: the new text is written over the old, then cut.
func updateHolder(path string, change func(*Holder)) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	h, _ := parseHolder(string(b))
	h.PID = os.Getpid()
	change(&h)
	text := h.lines()
	if _, err = f.WriteAt([]byte(text), 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(text))); err != nil {
		return err
	}
	return f.Close()
}

// Ready tells whether a bridge holds the lock at path and is ready: one
// that is stopped (SIGSTOP, a debugger) is not, whatever it said.
func Ready(path string) bool {
	h, err := ReadHolder(path)
	return err == nil && h.Ready && Running(path) && !procStopped(h.PID)
}

// procStopped tells whether process pid is stopped (state T or t in
// /proc/<pid>/stat); not knowing is no.
func procStopped(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// pid (comm) state …: comm may hold anything, the state follows its
	// last ')'.
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) {
		return false
	}
	return b[i+2] == 'T' || b[i+2] == 't'
}

// ErrGone is how WaitReady ends when the bridge it waits for is gone
// before it was ready.
var ErrGone = errors.New("the bridge ended before it was ready")

// WaitReady waits up to timeout for the bridge at path to be Ready.
// exited, closed once the bridge process the caller started is gone,
// ends it early unless another bridge holds the lock; nil: none started,
// it waits for the one holding the lock, and ends early once none does.
// Either early end is ErrGone.
func WaitReady(path string, timeout time.Duration, exited <-chan struct{}) error {
	deadline := time.Now().Add(timeout)
	started := exited != nil
	for {
		if Ready(path) {
			return nil
		}
		if !started && !Running(path) {
			return ErrGone
		}
		select {
		case <-exited:
			if !Running(path) {
				return ErrGone
			}
			started = false // another bridge serves: wait for that one
			exited = nil
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the bridge is not ready after %s", timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
