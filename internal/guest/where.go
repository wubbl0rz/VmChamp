package guest

import (
	"errors"
	"fmt"
)

// ErrNotVM is CheckVM's error outside a vmchamp vm.
var ErrNotVM = errors.New("not in a vmchamp vm")

// CheckVM tells whether this system is a vmchamp vm, where the tools of
// a vm run as root (vmchamp internal reclaimd, vmchamp internal guest hostname and
// settime): elsewhere, on a host, they would change its clock, its
// hostname or shrink its page cache. A vm is one whose InfoFile says
// backend=vm or, before the first start's Setup wrote InfoFile (its
// units run at boot), whose kernel command line has vmchamp's network
// mode (vmchamp.net) without a container engine's marker (a container
// sees its host's command line). The error wraps ErrNotVM and names
// what it found.
func CheckVM() error {
	if exists(InfoFile) {
		switch b := readKV(path(InfoFile))[InfoBackend]; b {
		case InfoBackendVM:
			return nil
		case InfoBackendContainer:
			return fmt.Errorf("%w: this is a vmchamp container machine (%s says %s=%s)", ErrNotVM, InfoFile, InfoBackend, b)
		default:
			return fmt.Errorf("%w: %s says %s=%q", ErrNotVM, InfoFile, InfoBackend, b)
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
