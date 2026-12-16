package hostproc

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Each calls note with the file and each argument of every process of
// this user (kern.procargs2 of another user's is denied).
func Each(note func(string)) error {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return err
	}
	for _, k := range ks {
		b, err := unix.SysctlRaw("kern.procargs2", int(k.Proc.P_pid))
		if err != nil {
			continue // a zombie, or gone
		}
		exe, argv, err := ParseProcArgs(b)
		if err != nil {
			continue
		}
		note(exe)
		for a := range strings.SplitSeq(string(argv), "\x00") {
			note(a)
		}
	}
	return nil
}
