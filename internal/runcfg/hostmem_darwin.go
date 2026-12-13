package runcfg

import "golang.org/x/sys/unix"

// HostMemory is the host's memory (hw.memsize) in bytes, 0 if unknown.
func HostMemory() int64 {
	n, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return int64(n)
}
