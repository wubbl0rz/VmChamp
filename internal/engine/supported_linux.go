package engine

import (
	"os"

	"golang.org/x/sys/unix"
)

// thisHostName is this host's name, "" if unknown.
func thisHostName() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// elsewhereOf returns an engine's host name (docker info's Name) if it is
// not this host, else "" (also when either is unknown).
func elsewhereOf(name string) string {
	if h := thisHostName(); name == "" || h == "" || name == h {
		return ""
	}
	return name
}

// otherKernel tells whether an engine reporting kernel runs on another
// kernel than ours (another host, a VM); false if either is unknown.
func otherKernel(kernel string) bool {
	var u unix.Utsname
	if kernel == "" || unix.Uname(&u) != nil {
		return false
	}
	return kernel != unix.ByteSliceToString(u.Release[:])
}

// hostCgroup1 tells whether this host's /sys/fs/cgroup is no cgroup2
// (cgroup v1, or the hybrid layout's tmpfs).
func hostCgroup1() bool {
	var st unix.Statfs_t
	if err := unix.Statfs("/sys/fs/cgroup", &st); err != nil {
		return false
	}
	return st.Type != unix.CGROUP2_SUPER_MAGIC
}
