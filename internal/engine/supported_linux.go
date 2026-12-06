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

// elsewhereOf is the name of an engine that says it is name (docker
// info's Name: its host's), if that is not this host: "" for this host
// or where either is unknown.
func elsewhereOf(name string) string {
	if h := thisHostName(); name == "" || h == "" || name == h {
		return ""
	}
	return name
}

// otherKernel tells whether an engine whose info says kernel runs on
// another kernel than this one (another host, a VM); false where either
// is unknown.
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
