package hostproc

import (
	"os"
	"strconv"
	"strings"
)

// Each calls note with the file and each argument of every visible
// process.
func Each(note func(string)) error {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		proc := "/proc/" + e.Name()
		if exe, err := os.Readlink(proc + "/exe"); err == nil {
			note(strings.TrimSuffix(exe, " (deleted)"))
		}
		// exe may be unreadable (another gid: sg docker), but argv[0]
		// still holds the path.
		if b, err := os.ReadFile(proc + "/cmdline"); err == nil {
			for a := range strings.SplitSeq(string(b), "\x00") {
				note(a)
			}
		}
	}
	return nil
}
