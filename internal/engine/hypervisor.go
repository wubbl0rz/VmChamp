package engine

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// hypervisor runs the vms of this host: qemu on Linux, krunHV on macOS. run
// is a vm's runtime dir. What is the same for both is around it: vmStart,
// vmStop, netd, consoled, the disks.
type hypervisor interface {
	// name is the vm process in messages.
	name() string
	// pidFile and errFile are the vm process's pidfile and stderr in run;
	// helperName(pidFile) is its key in helperExes.
	pidFile() string
	errFile() string
	// helpers are the pidfile names (helperName) of all start starts, the vm
	// process among them; leftovers the other files of an earlier boot,
	// removed before start.
	helpers() []string
	leftovers() []string
	// start starts what s needs and the vm, all detached, and returns the vm
	// process's pid once it can be controlled. vmStart has checked s, and
	// ends the helpers if start fails.
	start(ctx context.Context, s VMSpec) (int, error)
	// powerdown presses the guest's power button, quit ends the vm at once.
	powerdown(ctx context.Context, run string) error
	quit(ctx context.Context, run string) error
	// status is "running", "paused", …; cont continues a paused guest,
	// wakeup wakes one that sleeps ("suspended").
	status(ctx context.Context, run string) (string, error)
	cont(ctx context.Context, run string) error
	wakeup(ctx context.Context, run string) error
	// use is what the vm process pid uses.
	use(ctx context.Context, run string, pid int) (vmUse, error)
	// guestMem is the memory the guest uses (VMSpec.Balloon); errAskGuest if
	// only the guest can tell.
	guestMem(ctx context.Context, run string) (*GuestMem, error)
	// vsockUp tells whether the vsock device of a running vm works;
	// dialVsock connects to a port of its guest (VMSpec.Vsock).
	vsockUp(run string) bool
	dialVsock(ctx context.Context, run string, port uint32) (net.Conn, error)
	// netReturns tells whether the running vm connects to a new netd once
	// its own ended (VMSpec.NetSocket).
	netReturns(run string) bool
	// dropNet has the running vm, whose netd is gone, drop the frame it was
	// sending to it: without, it may never send one to the next netd.
	dropNet(ctx context.Context, run string) error
	// host is what DetectVMHost finds; lack says why no vms run here, ""
	// if they do; preflight checks what only a try tells, before a build.
	host() VMHost
	lack() string
	preflight(ctx context.Context) error
	// caps are the vm backend's.
	caps() Caps
}

// vmUse is what a vm process used until at: cpu since its start, and memory,
// the guest's included in both.
type vmUse struct {
	at  time.Time
	cpu time.Duration
	mem int64 // bytes
}

var errAskGuest = errors.New("the hypervisor does not know the guest's memory")

// usbPlugger is a hypervisor that can give a vm the host's USB devices
// (Caps.USB).
type usbPlugger interface {
	syncUSB(ctx context.Context, name, run string, picks []usb.Match) (USBSync, error)
}

// diskTrimmer is a hypervisor whose vms do not give the host back the space
// the guest frees in a qcow2 disk. trimDisk does, for one that no vm has open.
type diskTrimmer interface {
	trimDisk(path string) error
}

// trimDisk has the qcow2 path take no more space than it needs, holding its
// lock (lockDisk): a vm that runs on it makes that a *diskBusyError.
func trimDisk(path string) error {
	t, ok := hyper.(diskTrimmer)
	if !ok {
		return nil
	}
	f, err := lockDisk(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return t.trimDisk(path)
}

// hyper is this host's hypervisor; a var for tests.
var hyper = hostHypervisor

// openVM opens the vm process pid of the runtime dir run, if it still is one.
func openVM(pid int, run string) (*vmProc, bool) {
	return openProc(pid, helperName(hyper.pidFile()), run)
}
