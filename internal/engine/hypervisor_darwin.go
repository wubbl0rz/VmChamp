package engine

import (
	"context"
	"errors"
	"net"
	"runtime"
	"slices"

	"golang.org/x/sys/unix"
)

var hostHypervisor hypervisor = krunHV{}

// VMsHere: this system has a vm backend, whether or not this host can run it.
const VMsHere = false

// NoVMs says in a few words why a host that runs no vms does not.
const NoVMs = "no vm backend on macOS yet"

// VMsHint is how a host gets vms, "" if it cannot.
const VMsHint = ""

// NoMachinesHint tells a host without an engine how to get one.
const NoMachinesHint = "install and start Docker Desktop, Colima or podman machine"

// krunHV is libkrun on Hypervisor.framework, in a process of its own per vm.
// It only looks at the host so far: lack keeps vms from being made, and
// what would run one says errNoKrun (MACOS-PLAN.md, phases 4 and 5).
type krunHV struct{}

var errNoKrun = errors.New("the vm backend does not run on macOS yet")

func (krunHV) name() string        { return "libkrun" }
func (krunHV) pidFile() string     { return "krun.pid" }
func (krunHV) errFile() string     { return "krun.err" }
func (krunHV) helpers() []string   { return []string{"krun", "consoled"} }
func (krunHV) leftovers() []string { return []string{"krun.err"} }

func (krunHV) start(context.Context, VMSpec) (int, error)                  { return 0, errNoKrun }
func (krunHV) powerdown(context.Context, string) error                     { return errNoKrun }
func (krunHV) quit(context.Context, string) error                          { return errNoKrun }
func (krunHV) status(context.Context, string) (string, error)              { return "", errNoKrun }
func (krunHV) cont(context.Context, string) error                          { return errNoKrun }
func (krunHV) wakeup(context.Context, string) error                        { return errNoKrun }
func (krunHV) guestMem(context.Context, string) (*GuestMem, error)         { return nil, errNoKrun }
func (krunHV) dialVsock(context.Context, string, uint32) (net.Conn, error) { return nil, errNoKrun }

// vsockUp: the device is in the vm process, so it runs while that does.
func (krunHV) vsockUp(string) bool { return true }

func (krunHV) preflight(context.Context) error { return nil }

func (krunHV) host() VMHost {
	ok, _ := HVFSupport()
	return VMHost{Accel: ok, Vsock: true, Ping: pingAllowed()}
}

func (krunHV) lack() string { return krunLack(runtime.GOARCH) }

func krunLack(arch string) string {
	if arch != "arm64" {
		return "vms need a Mac with Apple Silicon: machines are containers here"
	}
	return errNoKrun.Error() + ": machines are containers here"
}

// krunCaps: the vsock device needs no tool, there is no USB passthrough,
// and nested only where Hypervisor.framework has it.
func krunCaps(nested bool) Caps {
	c := vmCaps
	if !nested {
		c.Sizes = slices.DeleteFunc(slices.Clone(c.Sizes), func(k string) bool { return k == SizeNested })
	}
	c.ClosedNeeds, c.USB = "", false
	return c
}

// caps asks the helper about nested, if vms run here at all.
func (k krunHV) caps() Caps {
	if k.lack() != "" {
		return krunCaps(false)
	}
	p, err := krunProbe()
	return krunCaps(err == nil && p.Nested)
}

// HVFSupport tells whether this Mac's CPU (or, in a VM, its host) offers
// Hypervisor.framework; err if the kernel does not say.
func HVFSupport() (bool, error) {
	v, err := unix.SysctlUint32("kern.hv_support")
	return v == 1, err
}
