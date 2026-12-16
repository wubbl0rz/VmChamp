package hostproc

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// From <sys/proc_info.h>.
const (
	procInfoCallPidInfo   = 2 // PROC_INFO_CALL_PIDINFO
	procInfoCallPidFDInfo = 3 // PROC_INFO_CALL_PIDFDINFO
	procPidListFDs        = 1 // PROC_PIDLISTFDS: struct proc_fdinfo[]
	procPidFDVnodeInfo    = 1 // PROC_PIDFDVNODEINFO: struct vnode_fdinfo
	proxFDTypeVnode       = 1 // PROX_FDTYPE_VNODE
	procFDInfoSize        = 8 // proc_fdinfo: int32 fd, uint32 type
	// vnode_fdinfo: proc_fileinfo (24 bytes), then vnode_info, whose
	// vinfo_stat starts with uint32 dev, uint16 mode, uint16 nlink, uint64 ino.
	vnodeFDInfoSize = 176
	vnodeDevOff     = 24
	vnodeInoOff     = 32
)

func procInfo(call, pid, flavor int, arg uint64, buf []byte) (int, error) {
	var p unsafe.Pointer
	if len(buf) > 0 {
		p = unsafe.Pointer(&buf[0])
	}
	n, _, e := syscall.Syscall6(unix.SYS_PROC_INFO, uintptr(call), uintptr(pid), uintptr(flavor), uintptr(arg), uintptr(p), uintptr(len(buf)))
	if e != 0 {
		return 0, e
	}
	return int(n), nil
}

// HasOpen tells whether process pid has the file at path open (one of its
// vnode fds is that file, by device and inode: proc_info, as lsof does).
func HasOpen(pid int, path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	n, err := procInfo(procInfoCallPidInfo, pid, procPidListFDs, 0, nil)
	if err != nil || n <= 0 {
		return false
	}
	buf := make([]byte, n+32*procFDInfoSize) // room for fds opened meanwhile
	if n, err = procInfo(procInfoCallPidInfo, pid, procPidListFDs, 0, buf); err != nil {
		return false
	}
	vi := make([]byte, vnodeFDInfoSize)
	for i := 0; i+procFDInfoSize <= n; i += procFDInfoSize {
		fd := int32(binary.LittleEndian.Uint32(buf[i:]))
		if binary.LittleEndian.Uint32(buf[i+4:]) != proxFDTypeVnode {
			continue
		}
		if m, err := procInfo(procInfoCallPidFDInfo, pid, procPidFDVnodeInfo, uint64(fd), vi); err != nil || m < vnodeInoOff+8 {
			continue
		}
		if binary.LittleEndian.Uint32(vi[vnodeDevOff:]) == uint32(st.Dev) && binary.LittleEndian.Uint64(vi[vnodeInoOff:]) == st.Ino {
			return true
		}
	}
	return false
}
