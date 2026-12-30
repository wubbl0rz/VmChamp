package hostproc

import (
	"os"
	"strconv"
	"syscall"
)

// InheritNothing marks every fd from 3 on close-on-exec, so a program this
// process starts gets only what it names (exec.Cmd.ExtraFiles). Call it
// before starting a helper that outlives the command (netd, the bridge,
// qemu, a desktop viewer): else it keeps whatever this process got from its
// caller without close-on-exec, a script's lock or a pipe, as long as it
// runs.
func InheritNothing() {
	ents, err := os.ReadDir("/dev/fd")
	if err != nil {
		return
	}
	for _, e := range ents {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
}
