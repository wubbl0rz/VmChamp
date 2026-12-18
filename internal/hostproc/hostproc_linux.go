package hostproc

import (
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

func procDir(pid int) string { return "/proc/" + strconv.Itoa(pid) }

// UID is the owner of pid (its /proc dir's).
func UID(pid int) (int, bool) {
	var st unix.Stat_t
	if unix.Stat(procDir(pid), &st) != nil {
		return 0, false
	}
	return int(st.Uid), true
}

// Cmdline is /proc/<pid>/cmdline once the process is past execve. Right
// after cmd.Start the child may still show its parent's argv (PF_FORKNOEXEC
// set) and then briefly none, so a live user process is waited for up to
// CmdlineWait; a zombie or kernel thread never gets one.
func Cmdline(pid int) ([]byte, error) {
	proc := procDir(pid)
	end := time.Now().Add(CmdlineWait)
	for wait := 100 * time.Microsecond; ; wait = min(2*wait, 10*time.Millisecond) {
		// stat first: once it shows the exec done, cmdline is the new one.
		st, err := os.ReadFile(proc + "/stat")
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(proc + "/cmdline")
		if err != nil || time.Now().After(end) {
			return b, err
		}
		live, forked := ParseStat(string(st))
		if !live || len(b) > 0 && !forked {
			return b, nil
		}
		time.Sleep(wait)
	}
}

// Exe is the path of pid's executable (" (deleted)" when replaced).
func Exe(pid int) (string, error) { return os.Readlink(procDir(pid) + "/exe") }

// StartTime is pid's start time; with the pid it names a process despite pid reuse.
func StartTime(pid int) (uint64, bool) {
	b, err := os.ReadFile(procDir(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	return ParseStart(string(b))
}

// Stopped tells whether pid is stopped (SIGSTOP, a debugger); not knowing is no.
func Stopped(pid int) bool {
	b, err := os.ReadFile(procDir(pid) + "/stat")
	return err == nil && ParseStopped(string(b))
}

// Proc is an open process (a pidfd): no pid reuse races.
type Proc struct {
	Pid int
	fd  int
}

// Open opens pid. Check who it is after the open: then it is this process.
func Open(pid int) (*Proc, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, err
	}
	return &Proc{pid, fd}, nil
}

func (p *Proc) Close() { unix.Close(p.fd) }

func (p *Proc) Signal(sig unix.Signal) { unix.PidfdSendSignal(p.fd, sig, nil, 0) }

// Wait tells whether the process ended within d. For a child, ended means
// a zombie: the caller reaps it.
func (p *Proc) Wait(d time.Duration) bool {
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
