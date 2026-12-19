package engine

import (
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// An emulated arm64 vm boots on the virt board under TCG, with the PL011
// console; the host's own keep q35 and KVM.
func TestEmulatedQemuArgs(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("emulation is for amd64 hosts")
	}
	s := VMSpec{Name: "m", CPUs: 2, MemMiB: 2048, Kernel: "/k", Initrd: "/i", Cmdline: "c",
		Disks: []VMDisk{{Path: "/d"}}, RuntimeDir: "/run/x", ConsoleLog: "/c", Arch: "arm64"}
	a := strings.Join(qemuArgs(s, "GenuineIntel"), " ")
	for _, want := range []string{"-machine virt,gic-version=3,memory-backend=mem", "-accel tcg,thread=multi", "-cpu max,pauth-impdef=on", "-smp 2", "virtio-blk-pci"} {
		if !strings.Contains(a, want) {
			t.Errorf("no %q in %s", want, a)
		}
	}
	for _, not := range []string{"-enable-kvm", "q35", "kvm-apic", "vmx"} {
		if strings.Contains(a, not) {
			t.Errorf("%q in %s", not, a)
		}
	}
	s.Arch = ""
	if a := strings.Join(qemuArgs(s, "GenuineIntel"), " "); !strings.Contains(a, "-enable-kvm") || !strings.Contains(a, "kvm-apic.vapic=false") {
		t.Errorf("host's: %s", a)
	}
	if !strings.Contains(machineCmdline("arm64"), "console=ttyAMA0") || !strings.Contains(machineCmdline(""), "console=ttyS0") {
		t.Errorf("cmdlines %q, %q", machineCmdline("arm64"), machineCmdline(""))
	}
}

func TestEmulatedVMReason(t *testing.T) {
	if EmulatedVMReason(runtime.GOARCH) != "" || EmulatedVMReason("") != "" {
		t.Error("the host's arch needs no emulation")
	}
	old, oldAssets, oldBin := emulatedHost, tcgAssets, guestBinaries["arm64"]
	t.Cleanup(func() { emulatedHost, tcgAssets, guestBinaries["arm64"] = old, oldAssets, oldBin })
	t.Setenv("VMCHAMP_QEMU_ARM64", "")
	t.Setenv("VMCHAMP_QEMU_USER_ARM64", "")
	t.Setenv("VMCHAMP_GUEST_BIN_ARM64", "")
	emulatedHost = false
	if r := EmulatedVMReason("riscv64"); !strings.Contains(r, "not emulated") {
		t.Errorf("riscv64: %q", r)
	}
	if runtime.GOARCH == "arm64" {
		return
	}
	emulatedHost, tcgAssets, guestBinaries["arm64"] = true, nil, nil
	if r := EmulatedVMReason("arm64"); !strings.Contains(r, "without the emulator for arm64") {
		t.Errorf("no bundle: %q", r)
	}
	t.Setenv("VMCHAMP_QEMU_ARM64", "/q")
	t.Setenv("VMCHAMP_QEMU_USER_ARM64", "/u")
	if r := EmulatedVMReason("arm64"); !strings.Contains(r, "no linux/arm64 build") {
		t.Errorf("no guest binary: %q", r)
	}
	t.Setenv("VMCHAMP_GUEST_BIN_ARM64", "/g")
	if r := EmulatedVMReason("arm64"); r != "" {
		t.Errorf("all from env: %q", r)
	}
}

// The builder's handler: aarch64 ELF executables, our interpreter, F so
// it works in containers, registered only when the binary differs.
func TestBinfmtScript(t *testing.T) {
	s := binfmtScript("abc")
	for _, want := range []string{
		":vmchamp-aarch64:M::\\x7fELF\\x02\\x01\\x01", "\\x02\\x00\\xb7\\x00:", ":/usr/local/lib/vmchamp/qemu-aarch64:POCF",
		"flock 9", "want='abc'", "echo -1 > $h/vmchamp-aarch64",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	bytes := func(s string) int { return len(regexp.MustCompile(`\\x[0-9a-f]{2}`).ReplaceAllString(s, "_")) }
	if bytes(aarch64Magic) != 20 || bytes(aarch64Mask) != 20 {
		t.Errorf("magic %d bytes, mask %d, want 20", bytes(aarch64Magic), bytes(aarch64Mask))
	}
}

// Both bundles of this build stay when pruning.
func TestOwnBundles(t *testing.T) {
	oldA, oldT := vmAssets, tcgAssets
	t.Cleanup(func() { vmAssets, tcgAssets = oldA, oldT })
	vmAssets, tcgAssets = []byte("a"), []byte("t")
	ids := ownBundles("/b")
	if len(ids) != 2 || ids[0] == ids[1] || !slices.ContainsFunc(ids, isHexID) {
		t.Errorf("ids %q", ids)
	}
}
