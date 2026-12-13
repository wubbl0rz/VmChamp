package bridge

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// proc_info(2), what libproc's proc_pidinfo and proc_pidfdinfo call
// (sys/proc_info.h); vmchamp is built without cgo.
const (
	procInfoPidInfo   = 2 // PROC_INFO_CALL_PIDINFO
	procInfoPidFDInfo = 3 // PROC_INFO_CALL_PIDFDINFO

	pidListFDs       = 1 // PROC_PIDLISTFDS: struct proc_fdinfo
	pidFDVnodeInfo   = 1 // PROC_PIDFDVNODEINFO: struct vnode_fdinfo
	fdTypeVnode      = 1 // PROX_FDTYPE_VNODE
	fdInfoSize       = 8 // sizeof(struct proc_fdinfo): int32 fd, uint32 type
	vnodeFDInfoSize  = 176
	vnodeFDInfoStat  = 24 // of vnode_fdinfo: after struct proc_fileinfo, vinfo_stat
	vinfoStatDev     = 0  // uint32 vst_dev
	vinfoStatIno     = 8  // uint64 vst_ino
	maxOpenFilesRead = 1 << 16
)

func procInfo(call, pid, flavor int, arg uint64, buf []byte) (int, error) {
	n, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, uintptr(call), uintptr(pid), uintptr(flavor), uintptr(arg),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}

// hasOpen tells whether process pid has the file at path open: the bridge
// keeps its lock file open as long as it holds the lock. Not knowing (a
// process of someone else) is no: Stop signals by it.
func hasOpen(pid int, path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	want, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || pid < 1 {
		return false
	}
	var fds []byte
	for size := 256 * fdInfoSize; ; size *= 2 {
		fds = make([]byte, size)
		n, err := procInfo(procInfoPidInfo, pid, pidListFDs, 0, fds)
		if err != nil {
			return false
		}
		if n < size || size >= maxOpenFilesRead*fdInfoSize {
			fds = fds[:n]
			break
		}
	}
	ne := binary.NativeEndian
	info := make([]byte, vnodeFDInfoSize)
	for ; len(fds) >= fdInfoSize; fds = fds[fdInfoSize:] {
		if ne.Uint32(fds[4:]) != fdTypeVnode {
			continue
		}
		n, err := procInfo(procInfoPidFDInfo, pid, pidFDVnodeInfo, uint64(ne.Uint32(fds)), info)
		if err != nil || n < vnodeFDInfoStat+vinfoStatIno+8 {
			continue // closed since
		}
		st := info[vnodeFDInfoStat:]
		if int32(ne.Uint32(st[vinfoStatDev:])) == want.Dev && ne.Uint64(st[vinfoStatIno:]) == want.Ino {
			return true
		}
	}
	return false
}

// procStopped tells whether process pid is stopped; not knowing is no.
func procStopped(pid int) bool {
	const sstop = 4 // sys/proc.h SSTOP
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return err == nil && int(k.Proc.P_pid) == pid && k.Proc.P_stat == sstop
}
