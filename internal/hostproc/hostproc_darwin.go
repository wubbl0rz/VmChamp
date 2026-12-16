package hostproc

import (
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

// From <sys/proc.h>.
const (
	pExec = 0x4000 // P_EXEC: has exec'd
	sStop = 4      // SSTOP
	sZomb = 5      // SZOMB
)

func kinfo(pid int) (*unix.KinfoProc, bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp.Proc.P_pid != int32(pid) {
		return nil, false
	}
	return kp, true
}

// UID is the real uid of pid.
func UID(pid int) (int, bool) {
	kp, ok := kinfo(pid)
	if !ok {
		return 0, false
	}
	return int(kp.Eproc.Pcred.P_ruid), true
}

// procArgs is pid's exec path and argv (kern.procargs2) once it is past
// execve: right after fork it still has its parent's, so a live process
// without P_EXEC is waited for up to CmdlineWait. A zombie has none.
func procArgs(pid int) (string, []byte, error) {
	end := time.Now().Add(CmdlineWait)
	for wait := 100 * time.Microsecond; ; wait = min(2*wait, 10*time.Millisecond) {
		kp, ok := kinfo(pid)
		if !ok {
			return "", nil, errors.New("no such process")
		}
		if kp.Proc.P_stat == sZomb {
			return "", nil, errors.New("a zombie")
		}
		if kp.Proc.P_flag&pExec != 0 || time.Now().After(end) {
			b, err := unix.SysctlRaw("kern.procargs2", pid)
			if err != nil {
				return "", nil, err
			}
			return ParseProcArgs(b)
		}
		time.Sleep(wait)
	}
}

// Cmdline is pid's argv as Linux's /proc/<pid>/cmdline has it.
func Cmdline(pid int) ([]byte, error) {
	_, b, err := procArgs(pid)
	return b, err
}

// Exe is the path pid was exec'd with.
func Exe(pid int) (string, error) {
	p, _, err := procArgs(pid)
	return p, err
}

// StartTime is pid's start time in microseconds; with the pid it names a
// process despite pid reuse.
func StartTime(pid int) (uint64, bool) {
	kp, ok := kinfo(pid)
	if !ok {
		return 0, false
	}
	t := kp.Proc.P_starttime
	return uint64(t.Sec)*1e6 + uint64(t.Usec), true
}

// Stopped tells whether pid is stopped (SIGSTOP, a debugger); not knowing is no.
func Stopped(pid int) bool {
	kp, ok := kinfo(pid)
	return ok && kp.Proc.P_stat == sStop
}

// Proc is an open process: a kqueue watching its exit (EVFILT_PROC,
// NOTE_EXIT). macOS has no pidfd: Signal goes by pid, so check who it is
// after Open (a pid reused after that check is the only window left).
type Proc struct {
	Pid   int
	kq    int
	ended bool // the one-shot NOTE_EXIT came: later Waits see it too
}

// Open opens pid: from here on Wait sees its end.
func Open(pid int) (*Proc, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(kq)
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	ev.Fflags = unix.NOTE_EXIT
	if _, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		unix.Close(kq)
		return nil, err
	}
	return &Proc{Pid: pid, kq: kq}, nil
}

func (p *Proc) Close() { unix.Close(p.kq) }

func (p *Proc) Signal(sig unix.Signal) { unix.Kill(p.Pid, sig) }

// Wait tells whether the process ended within d. For a child, ended means
// a zombie: the caller reaps it.
func (p *Proc) Wait(d time.Duration) bool {
	if p.ended {
		return true
	}
	end := time.Now().Add(d)
	for {
		left := max(time.Until(end), 0)
		ts := unix.NsecToTimespec(left.Nanoseconds())
		ev := make([]unix.Kevent_t, 1)
		n, err := unix.Kevent(p.kq, nil, ev, &ts)
		if err == unix.EINTR {
			continue
		}
		p.ended = err == nil && n > 0
		return p.ended
	}
}
