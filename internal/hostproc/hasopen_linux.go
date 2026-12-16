package hostproc

import (
	"os"
	"path/filepath"
)

// HasOpen tells whether process pid has the file at path open (one of
// its /proc/<pid>/fd is that file).
func HasOpen(pid int, path string) bool {
	want, err := os.Stat(path)
	if err != nil {
		return false
	}
	dir := procDir(pid) + "/fd"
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
