// Package hostproc tells who a host process is and waits for its end,
// per OS: /proc and pidfds on Linux, sysctl and kqueue on macOS. vmchamp
// finds its helper daemons (netd, the bridge, qemu) by pidfile and must
// tell a live helper from a reused pid or a zombie.
package hostproc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"
)

// CmdlineWait bounds Cmdline's wait for a process in execve.
const CmdlineWait = time.Second

// ErrUnsupported: this OS has no way to tell.
var ErrUnsupported = errors.ErrUnsupported

// Args splits a Cmdline (NUL-terminated strings) into argv.
func Args(b []byte) []string {
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

// ParseStat parses a /proc/<pid>/stat line: live means it has or will have
// an argv (not dead, zombie or kernel thread), forked that it has not
// exec'd since fork.
func ParseStat(stat string) (live, forked bool) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return false, false
	}
	// f[0] is field 3 (state), f[6] field 9 (flags).
	f := strings.Fields(stat[i+1:])
	if len(f) < 7 || strings.ContainsAny(f[0], "ZXx") {
		return false, false
	}
	flags, err := strconv.ParseUint(f[6], 10, 64)
	const pfForkNoExec, pfKthread = 0x40, 0x00200000
	if err != nil || flags&pfKthread != 0 {
		return false, false
	}
	return true, flags&pfForkNoExec != 0
}

// ParseStart is the start time (field 22) of a /proc/<pid>/stat line.
func ParseStart(s string) (uint64, bool) {
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state): the start time, field 22, is f[19].
	if len(f) < 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(f[19], 10, 64)
	return n, err == nil
}

// ParseStopped tells whether a /proc/<pid>/stat line is of a stopped
// process (state T or t); comm may hold anything, the state follows its
// last ')'.
func ParseStopped(s string) bool {
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return false
	}
	return s[i+2] == 'T' || s[i+2] == 't'
}

// ParseProcArgs splits macOS's kern.procargs2 of a process: argc (32 bit,
// little endian), the exec path, NUL padding, argv, then the environment.
// It returns the exec path and argv as /proc's cmdline has it (each
// NUL-terminated); the environment is left out.
func ParseProcArgs(b []byte) (exe string, cmdline []byte, err error) {
	if len(b) < 4 {
		return "", nil, errors.New("procargs: too short")
	}
	argc := int(binary.LittleEndian.Uint32(b))
	b = b[4:]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return "", nil, errors.New("procargs: no exec path")
	}
	exe, b = string(b[:i]), b[i:]
	for len(b) > 0 && b[0] == 0 {
		b = b[1:]
	}
	for n := 0; n < argc && len(b) > 0; n++ {
		j := bytes.IndexByte(b, 0)
		if j < 0 {
			j = len(b)
		}
		cmdline = append(append(cmdline, b[:j]...), 0)
		if j == len(b) {
			break
		}
		b = b[j+1:]
	}
	return exe, cmdline, nil
}
