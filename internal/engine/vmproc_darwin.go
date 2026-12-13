package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// sys/proc.h
const (
	procZombie = 5      // SZOMB
	procExeced = 0x4000 // P_EXEC
)

// kinfo is what the kernel says of process pid.
func kinfo(pid int) (*unix.KinfoProc, error) {
	if pid < 1 {
		return nil, unix.ESRCH
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return nil, err
	}
	if int(k.Proc.P_pid) != pid {
		return nil, unix.ESRCH
	}
	return k, nil
}

// openProc opens pid if it still is the helper of pidfile name in the
// runtime dir dir (helperIs): a kqueue told of its exit.
func openProc(pid int, name, dir string) (*vmProc, bool) {
	fd, err := unix.Kqueue()
	if err != nil {
		return nil, false
	}
	unix.CloseOnExec(fd)
	ev := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD, Fflags: unix.NOTE_EXIT}
	// helperIs after the registration: fd is told of this process.
	if _, err := unix.Kevent(fd, []unix.Kevent_t{ev}, nil, nil); err != nil || !helperIs(pid, name, dir) {
		unix.Close(fd)
		return nil, false
	}
	return &vmProc{pid, fd}, true
}

// close lets go of p. fd is -1 once p was seen to end (wait).
func (p *vmProc) close() {
	if p.fd >= 0 {
		unix.Close(p.fd)
		p.fd = -1
	}
}

// signal signals p unless it has ended. Without pidfds a PID reused
// between the look and the kill is signaled: microseconds, after an exit.
func (p *vmProc) signal(sig unix.Signal) {
	if !p.wait(0) {
		unix.Kill(p.pid, sig)
	}
}

// wait tells whether the process ended within d. For a child, ended means
// a zombie: the caller reaps it.
func (p *vmProc) wait(d time.Duration) bool {
	if p.fd < 0 {
		return true
	}
	end := time.Now().Add(d)
	for {
		ts := unix.NsecToTimespec(int64(max(0, time.Until(end))))
		var evs [1]unix.Kevent_t
		n, err := unix.Kevent(p.fd, nil, evs[:], &ts)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			return false
		}
		p.close() // told once only
		return true
	}
}

// procMine tells whether pid is a process of this user.
func procMine(pid int) bool {
	k, err := kinfo(pid)
	return err == nil && int(k.Eproc.Ucred.Uid) == os.Getuid()
}

// procArgs is the file pid runs, as it was exec'd, and its arguments, each
// ended by a NUL (as /proc/<pid>/cmdline on Linux); only of the user's own
// processes. It leaves out the environment, which follows them.
func procArgs(pid int) (exe string, argv []byte, err error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, err
	}
	return parseProcArgs(b)
}

// parseProcArgs parses a kern.procargs2: argc, the file, NULs, the
// arguments, the environment.
func parseProcArgs(b []byte) (exe string, argv []byte, err error) {
	bad := errors.New("kern.procargs2: cut short")
	if len(b) < 4 {
		return "", nil, bad
	}
	argc := int(int32(binary.NativeEndian.Uint32(b)))
	path, rest, ok := bytes.Cut(b[4:], []byte{0})
	if !ok {
		return "", nil, bad
	}
	rest = bytes.TrimLeft(rest, "\x00")
	end := 0
	for range argc {
		i := bytes.IndexByte(rest[end:], 0)
		if i < 0 {
			return "", nil, bad
		}
		end += i + 1
	}
	return string(path), rest[:end], nil
}

// procExe is the path of the file pid runs.
func procExe(pid int) (string, error) {
	exe, _, err := procArgs(pid)
	return exe, err
}

// procCmdline is pid's argv once the process is past execve: right after a
// fork the child still shows its parent's. A live process is waited for up
// to cmdlineWait; a zombie has none.
func procCmdline(pid int) ([]byte, error) {
	end := time.Now().Add(cmdlineWait)
	for wait := 100 * time.Microsecond; ; wait = min(2*wait, 10*time.Millisecond) {
		k, err := kinfo(pid)
		if err != nil {
			return nil, err
		}
		if k.Proc.P_stat == procZombie {
			return nil, nil
		}
		_, argv, err := procArgs(pid)
		if err == nil && k.Proc.P_flag&procExeced != 0 || time.Now().After(end) {
			return argv, err
		}
		time.Sleep(wait)
	}
}

// procStart is pid's start time (microseconds); with the PID it names a
// process despite PID reuse.
func procStart(pid int) (uint64, bool) {
	k, err := kinfo(pid)
	if err != nil {
		return 0, false
	}
	t := k.Proc.P_starttime
	return uint64(t.Sec)*1e6 + uint64(t.Usec), true
}

// eachProc calls note with the file and each argument of every process of
// this user.
func eachProc(note func(string)) error {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return err
	}
	for _, k := range ks {
		exe, argv, err := procArgs(int(k.Proc.P_pid))
		if err != nil {
			continue // a zombie, or gone
		}
		note(exe)
		for a := range strings.SplitSeq(string(argv), "\x00") {
			note(a)
		}
	}
	return nil
}
