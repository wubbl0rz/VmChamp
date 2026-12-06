package engine

import (
	"os"
	"path/filepath"
	"strings"
)

// MachinePaths are where vmchamp keeps a machine's files on the host, for
// vmchamp status --verbose. "" is a path not known (or of none: a
// container has no machine dir). Finding them makes and changes nothing.
type MachinePaths struct {
	Dir      string // vm: the machine dir (root disk, kernel, initrd, console.log, machine.json)
	Run      string // the runtime dir: a vm's sockets and pidfiles, a container's netd's
	Base     string // vm: the base disk dir it was made of (its state says)
	GuestBin string // vm: the guest binary dir it booted with (its runtime dir says)
}

// PathsOf are the paths of m; eng is the engine a container is of
// (BaseEngine, as its vmchamp.engine label says), "" if not known: then
// it has no runtime dir.
func PathsOf(m *Machine, eng string) MachinePaths {
	var p MachinePaths
	if m.Backend != BackendVM {
		if eng != "" {
			p.Run, _ = containerRunDirRead(eng, m.Name)
		}
		return p
	}
	dir, err := vmDir(m.Name)
	if err != nil {
		return p
	}
	p.Dir = dir
	// A vm machine's Image is the base disk dir's name (vmState.Base).
	if b := m.Image; b != "" && b != "." && b != ".." && !strings.ContainsAny(b, "/\x00") {
		if bases, err := VMBasesDir(); err == nil {
			p.Base = filepath.Join(bases, b)
		}
	}
	p.Run, _ = vmRuntimeDirRead(m.Name)
	if p.Run != "" {
		if b, err := os.ReadFile(filepath.Join(p.Run, guestBinRef)); err == nil {
			p.GuestBin = strings.TrimSpace(string(b))
		}
	}
	return p
}
