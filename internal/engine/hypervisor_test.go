package engine

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// The tests run QEMU's code on macOS too; krun has its own
// (hypervisor_darwin_test.go).
func init() { hyper = qemu{} }

// fakeHyper is a hypervisor without a VM: its start makes a helper of the
// pidfile virtiofsd-x.pid and fails.
type fakeHyper struct {
	qemu
	onStart func(VMSpec) (int, error)
}

func (fakeHyper) name() string        { return "fake" }
func (fakeHyper) leftovers() []string { return []string{"old.sock"} }
func (fakeHyper) caps() Caps          { return Caps{Kind: KindVM, Noun: "vm", Sizes: SizeSet{SizeCPUs}} }
func (fakeHyper) lack() string        { return "no fake" }
func (fakeHyper) dialVsock(context.Context, string, uint32) (net.Conn, error) {
	return nil, errNoLogin
}
func (f fakeHyper) start(_ context.Context, s VMSpec) (int, error) { return f.onStart(s) }

var errNoLogin = os.ErrDeadlineExceeded

func swapHyper(t *testing.T, h hypervisor) {
	old := hyper
	hyper = h
	t.Cleanup(func() { hyper = old })
}

// What vmStart does for every hypervisor: leftovers of an earlier boot go,
// and after a failed start so do the helpers it started.
func TestVMStartFails(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "old.sock"), nil, 0o600)
	pid := 0
	swapHyper(t, fakeHyper{onStart: func(s VMSpec) (int, error) {
		if _, err := os.Stat(filepath.Join(dir, "old.sock")); err == nil {
			t.Error("start found a leftover of the boot before")
		}
		pid = fakeHelper(t, dir, "virtiofsd", "virtiofsd-x.pid").Process.Pid
		return 0, errNoLogin
	}})
	_, err := vmStart(context.Background(), VMSpec{Name: "web", CPUs: 1, MemMiB: 512, Kernel: "k", Initrd: "i",
		Disks: []VMDisk{{Path: "d"}}, RuntimeDir: dir, ConsoleLog: "/c"})
	if err == nil || err.Error() != "vm web: "+errNoLogin.Error() {
		t.Errorf("error %v", err)
	}
	if pid == 0 || exeIs(pid, []string{"virtiofsd"}) {
		t.Errorf("helper %d still runs", pid)
	}
}

// The vm backend's caps, and what follows from them, are its hypervisor's.
func TestHypervisorCaps(t *testing.T) {
	if !Resizable(BackendVM, "usb") || !Resizable(BackendVM, SizeNested) || ClosedNeeds(BackendVM, false) == "" {
		t.Error("QEMU: no USB, nested or vsock tool")
	}
	if _, ok := hyper.(usbPlugger); ok != hyper.caps().USB {
		t.Error("QEMU: Caps.USB without syncUSB, or the reverse")
	}
	swapHyper(t, fakeHyper{})
	if Resizable(BackendVM, "usb") || Resizable(BackendVM, SizeNested) || !Resizable(BackendVM, SizeCPUs) || !Resizable(BackendVM, "mounts") {
		t.Errorf("not the hypervisor's caps: %+v", CapsOf(BackendVM))
	}
	if Resizable(BackendContainer, "usb") || Resizable(BackendContainer, "mounts") {
		t.Error("a container takes them in place")
	}
	if ClosedNeeds(BackendVM, false) != "" || !HasVsock() || !slices.Contains(CapsOf(BackendVM).Networks(false), NetClosed) {
		t.Error("network closed needs a tool the hypervisor does not")
	}
	if CanQEMU() || NoVMsReason() != "no fake" {
		t.Errorf("CanQEMU %v, %q", CanQEMU(), NoVMsReason())
	}
}

// noUSB is a hypervisor without USB passthrough.
type noUSB struct{ hypervisor }

func TestSyncUSBRefused(t *testing.T) {
	swapHyper(t, noUSB{fakeHyper{}})
	if _, err := VMSyncUSB(context.Background(), "web", []usb.Match{}); err == nil || !strings.Contains(err.Error(), "fake passes no USB devices") {
		t.Errorf("error %v", err)
	}
}
