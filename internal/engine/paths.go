package engine

import "fmt"

// MachinePaths are a machine's files on the host, for status --verbose; ""
// if unknown or none. Read only.
type MachinePaths struct {
	Dir      string // vm: the machine dir (root disk, kernel, initrd, console.log, machine.json)
	Console  string // its console log (Caps.Console): a vm's, in Dir
	Run      string // the runtime dir: a vm's sockets and pidfiles, a container's netd's
	Base     string // vm: the base disk dir it was made of (its state says)
	GuestBin string // vm: the guest binary dir it booted with (its runtime dir says)
}

// pather is a backend that knows where its machines' files are.
type pather interface {
	paths(m *Machine, eng string) MachinePaths
}

// PathsOf are m's paths; eng is a container's engine (BaseEngine), "" if
// unknown, and then there is no runtime dir.
func PathsOf(m *Machine, eng string) MachinePaths {
	if b, err := BackendNamed(m.Backend); err == nil {
		if p, ok := b.(pather); ok {
			return p.paths(m, eng)
		}
	}
	return MachinePaths{}
}

// ConsoleLog is the console log path of machine name (Caps.Console), existing or not.
func ConsoleLog(backend, name string) (string, error) {
	if p := PathsOf(&Machine{Name: name, Backend: backend}, "").Console; p != "" {
		return p, nil
	}
	return "", fmt.Errorf("a machine of the backend %s has no console log here", backend)
}
