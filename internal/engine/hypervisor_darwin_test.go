package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Until phase 5 no vm starts on macOS: lack says so before one is made,
// and a start that got there all the same ends with the same words.
func TestKrun(t *testing.T) {
	swapHyper(t, hostHypervisor)
	if CanQEMU() || DetectVMHost().OK() {
		t.Error("vms run")
	}
	if why := NoVMsReason(); !strings.Contains(why, "machines are containers here") || strings.Contains(why, "kvm") {
		t.Errorf("reason %q", why)
	}
	for arch, want := range map[string]string{"arm64": "does not run on macOS yet", "amd64": "Apple Silicon"} {
		if got := krunLack(arch); !strings.Contains(got, want) {
			t.Errorf("%s: %q", arch, got)
		}
	}
	dir := t.TempDir()
	_, err := vmStart(context.Background(), VMSpec{Name: "web", CPUs: 1, MemMiB: 512, Kernel: "k", Initrd: "i",
		Disks: []VMDisk{{Path: "d"}}, RuntimeDir: dir + "/run", ConsoleLog: "/c"})
	if !errors.Is(err, errNoKrun) {
		t.Errorf("start: %v", err)
	}
	if strings.Contains(ErrNoMachines.Error(), "kvm") || !strings.Contains(ErrNoMachines.Error(), "Docker Desktop") {
		t.Errorf("ErrNoMachines: %v", ErrNoMachines)
	}
}

func TestKrunCaps(t *testing.T) {
	swapHyper(t, hostHypervisor)
	c := CapsOf(BackendVM)
	if c.USB || c.Sizes.Has(SizeNested) || c.ClosedNeeds != "" {
		t.Errorf("caps %+v", c)
	}
	if _, ok := hyper.(usbPlugger); ok {
		t.Error("krun plugs USB devices")
	}
	if !c.Sizes.Has(SizeMemory) || !c.Sizes.Has(SizeBalloon) || c.Kind != KindVM || !slices.Contains(c.Networks(HasVsock()), NetClosed) {
		t.Errorf("caps lost: %+v", c)
	}
	if n := krunCaps(true); !n.Sizes.Has(SizeNested) || n.USB {
		t.Errorf("caps with nested: %+v", n)
	}
	if !vmCaps.Sizes.Has(SizeNested) {
		t.Error("krun's caps changed QEMU's")
	}
}

func TestStartHintDarwin(t *testing.T) {
	for host, want := range map[string]string{
		"unix:///var/run/docker.sock":                                        "Docker Desktop",
		"unix:///Users/u/.colima/default/docker.sock":                        "colima start",
		"unix:///Users/u/.local/share/containers/podman/machine/podman.sock": "podman machine start",
	} {
		if got := StartHint(Endpoint{Host: host}); !strings.Contains(got, want) || strings.Contains(got, "systemctl") {
			t.Errorf("%s: %q", host, got)
		}
	}
}
