package bridge

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// hasOpen tells whether process pid has the file at path open (one of
// its /proc/<pid>/fd is that file): the bridge keeps its lock file open
// as long as it holds the lock.
func hasOpen(pid int, path string) bool {
	want, err := os.Stat(path)
	if err != nil {
		return false
	}
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		if fi, err := os.Stat(filepath.Join(dir, fd.Name())); err == nil && os.SameFile(fi, want) {
			return true
		}
	}
	return false
}

// procStopped tells whether process pid is stopped (state T or t in
// /proc/<pid>/stat); not knowing is no.
func procStopped(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// pid (comm) state …: comm may hold anything, the state follows its
	// last ')'.
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) {
		return false
	}
	return b[i+2] == 'T' || b[i+2] == 't'
}
