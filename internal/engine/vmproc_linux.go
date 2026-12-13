package engine

import (
	"os"
	"strconv"
	"strings"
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

// procMine tells whether pid is a process of this user.
func procMine(pid int) bool {
	var st unix.Stat_t
	return unix.Stat("/proc/"+strconv.Itoa(pid), &st) == nil && int(st.Uid) == os.Getuid()
}

// procExe is the path of the file pid runs.
func procExe(pid int) (string, error) { return os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe") }

// procCmdline is /proc/<pid>/cmdline once the process is past execve. Right
// after cmd.Start the child may still show its parent's argv (PF_FORKNOEXEC
// set) and then briefly none, so a live user process is waited for up to
// cmdlineWait; a zombie or kernel thread never gets one.
func procCmdline(pid int) ([]byte, error) {
	proc := "/proc/" + strconv.Itoa(pid)
	end := time.Now().Add(cmdlineWait)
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
		live, forked := procState(string(st))
		if !live || len(b) > 0 && !forked {
			return b, nil
		}
		time.Sleep(wait)
	}
}

// procStart is pid's start time (stat field 22); with the PID it names a process despite PID reuse.
func procStart(pid int) (uint64, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	return parseProcStart(string(b))
}

// eachProc calls note with the file and each argument of every visible
// process.
func eachProc(note func(string)) error {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		proc := "/proc/" + e.Name()
		if exe, err := os.Readlink(proc + "/exe"); err == nil {
			note(strings.TrimSuffix(exe, " (deleted)"))
		}
		// exe may be unreadable (another gid: sg docker), but argv[0]
		// still holds the path.
		if b, err := os.ReadFile(proc + "/cmdline"); err == nil {
			for a := range strings.SplitSeq(string(b), "\x00") {
				note(a)
			}
		}
	}
	return nil
}
