package engine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// sandboxRootIs tells whether a child of the virtiofsd pid has entered
// its namespace sandbox in the directory dir: its root (after
// pivot_root, /proc/<child>/root) is dir's inode. Before that, its root
// is the host's /.
func sandboxRootIs(pid int, dir *os.File) bool {
	var want unix.Stat_t
	if unix.Fstat(int(dir.Fd()), &want) != nil {
		return false
	}
	for _, c := range procChildren(pid) {
		var st unix.Stat_t
		if unix.Stat("/proc/"+strconv.Itoa(c)+"/root", &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			return true
		}
	}
	return false
}

// procChildren are the child processes of pid: those whose parent it
// is, by /proc/<n>/stat (the children files need CONFIG_PROC_CHILDREN).
func procChildren(pid int) []int {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	var out []int
	for _, s := range stats {
		b, err := os.ReadFile(s)
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parens.
		i := strings.LastIndexByte(string(b), ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+1:]))
		if len(f) < 2 || f[1] != strconv.Itoa(pid) {
			continue
		}
		if n, err := strconv.Atoi(filepath.Base(filepath.Dir(s))); err == nil {
			out = append(out, n)
		}
	}
	return out
}
