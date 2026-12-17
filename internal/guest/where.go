package guest

import (
	"errors"
	"fmt"
)

// ErrNotVM is CheckVM's error outside a vmchamp vm.
var ErrNotVM = errors.New("not in a vmchamp vm")

// CheckVM guards the vm-only root tools (reclaimd, hostname, settime),
// which on a host would change its clock, hostname or page cache. A vm's
// InfoFile says kernel=own; before Setup wrote it, the kernel command
// line has vmchamp.net and no container marker is present (a container
// sees its host's command line). The error wraps ErrNotVM.
func CheckVM() error {
	if exists(InfoFile) {
		switch k := readKV(path(InfoFile))[InfoKernel]; k {
		case InfoKernelOwn:
			return nil
		case InfoKernelHost:
			return fmt.Errorf("%w: this is a vmchamp container machine, on a kernel it shares (%s says %s=%s)", ErrNotVM, InfoFile, InfoKernel, k)
		default:
			return fmt.Errorf("%w: %s says %s=%q", ErrNotVM, InfoFile, InfoKernel, k)
		}
	}
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if exists(f) {
			return fmt.Errorf("%w: a container (%s), without %s", ErrNotVM, f, InfoFile)
		}
	}
	if parseCmdline(readString("/proc/cmdline"))[cmdlineNet] != "" {
		return nil
	}
	return fmt.Errorf("%w: no %s and no %s on the kernel command line", ErrNotVM, InfoFile, cmdlineNet)
}
