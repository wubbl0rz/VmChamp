package runcfg

import "os"

// HostMemory is the host's memory (MemTotal) in bytes, 0 if unknown.
func HostMemory() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	return parseMemTotal(f)
}
