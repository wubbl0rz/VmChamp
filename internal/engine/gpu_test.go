package engine

import (
	"slices"
	"strings"
	"testing"
)

func TestParseGPU(t *testing.T) {
	for in, want := range map[string]string{"": "", "off": "", " Native ": GPUNative, "native": GPUNative} {
		if got, err := ParseGPU(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"venus", "on", "true", "amd"} {
		if _, err := ParseGPU(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

// TestQemuArgsGPU: a GPU machine gets the render node as an fd (never a
// path QEMU opens), native context only, the D-Bus display (p2p, no GL in
// QEMU) and its own QMP socket, and keeps QEMU's sandbox.
func TestQemuArgsGPU(t *testing.T) {
	s := VMSpec{Disks: []VMDisk{{Path: "d"}}, RuntimeDir: "/r", GPU: GPUNative, MachineDir: "/m", GPUMemMiB: 6000, GPUNode: "/dev/dri/renderD128"}
	a := strings.Join(qemuArgs(s, "AuthenticAMD"), "\n")
	for _, w := range []string{
		"-device\nvirtio-gpu-gl-pci,id=gpu,drm_native_context=on,blob=on,hostmem=8192M,drm-mem-limit=6000M,xres=1920,yres=1080,drm-rendernode=/dev/dri/renderD128",
		"-device\nvirtio-keyboard-pci",
		"-device\nvirtio-tablet-pci",
		"-display\ndbus,p2p=on,gl=off,dmabuf=on",
		"-qmp\nunix:/r/qmp-display.sock,server=on,wait=off",
		"-sandbox\non,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
	} {
		if !strings.Contains(a, w) {
			t.Errorf("want %q in\n%s", w, a)
		}
	}
	for _, no := range []string{"-display\nnone", "-add-fd", "fdset", "venus", "gl=on", "egl"} {
		if strings.Contains(a, no) {
			t.Errorf("%q in\n%s", no, a)
		}
	}
	s.GPU = ""
	if a := strings.Join(qemuArgs(s, "AuthenticAMD"), " "); strings.Contains(a, "gpu") || strings.Contains(a, "dbus") || !strings.Contains(a, "-display none") {
		t.Errorf("no gpu: %s", a)
	}
}

func TestCheckSpecGPU(t *testing.T) {
	ok := VMSpec{Name: "a", CPUs: 1, MemMiB: 512, Kernel: "k", Initrd: "i", Disks: []VMDisk{{Path: "d"}}, RuntimeDir: "/r", ConsoleLog: "/c", GPU: GPUNative, MachineDir: "/m", GPUMemMiB: 512, GPUNode: "/dev/dri/renderD128"}
	if err := checkSpec(ok); err != nil {
		t.Fatal(err)
	}
	bad := ok
	bad.MachineDir = ""
	if checkSpec(bad) == nil {
		t.Fatal("no machine dir accepted")
	}
	bad = ok
	bad.GPUNode = ""
	if checkSpec(bad) == nil {
		t.Fatal("no render node accepted")
	}
	bad = ok
	bad.GPUMemMiB = 0
	if checkSpec(bad) == nil {
		t.Fatal("no GPU memory budget accepted")
	}
	bad = ok
	bad.GPU = "venus"
	if checkSpec(bad) == nil {
		t.Fatal("venus accepted")
	}
}

// TestGPUQemuCmd: a GPU machine's qemu runs under vmchamp's confine,
// Landlock required (VM-F2: the render node sits in QEMU), with a rule
// for its one render node and no other device of /dev/dri.
func TestGPUQemuCmd(t *testing.T) {
	old, oldNeed := confineExe, gpuNeedLandlock
	t.Cleanup(func() { confineExe, gpuNeedLandlock = old, oldNeed })
	confineExe = func() (string, error) { return "/bin/vmchamp", nil }
	gpuNeedLandlock = func() bool { return true }
	dir := t.TempDir()
	spec := VMSpec{RuntimeDir: "/r", MachineDir: dir, GPU: GPUNative, GPUNode: "/dev/dri/renderD129", Disks: []VMDisk{{Path: dir + "/none.raw"}}}
	cmd, err := gpuQemuCmd(spec, "/q/qemu", "/q/share", []string{"-name", "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/bin/vmchamp", "internal", "confine", "--need-landlock", "--rw", "/r", "--rw", dir, "--rw", "/dev/kvm", "--rw", "/dev/dri/renderD129",
		"--ro", "/q/share", "--ro", "/sys/dev/char", "--ro", "/sys/devices", "--ro", "/sys/bus/pci", "--", "/q/qemu", "-name", "x"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("argv\n%q\nwant\n%q", cmd.Args, want)
	}
	if len(cmd.ExtraFiles) != 0 || strings.Contains(strings.Join(cmd.Args, " "), "--rw /dev/dri ") {
		t.Fatalf("more than the render node: %q %v", cmd.Args, cmd.ExtraFiles)
	}
}

func TestQemuConfineBacking(t *testing.T) {
	p := QemuConfine("/r", "/m", "/dev/dri/renderD128", []string{"/m/layer.qcow2", "/b/root.raw", "/b/root.raw", ""}, "")
	if !slices.Equal(p.RO, append([]string{"/b/root.raw"}, gpuSysfs...)) || !p.NeedLandlock || p.NoConnect {
		t.Fatalf("%+v", p)
	}
}

// TestGPUMemBudget: every GPU machine has a GPU memory budget (gpuhang
// §3: without one a guest took the host's memory), a quarter of the
// host's by default, and a host-visible window at least as large, so
// the budget refuses before the window overflows.
func TestGPUMemBudget(t *testing.T) {
	old := hostMemMiB
	t.Cleanup(func() { hostMemMiB = old })
	hostMemMiB = func() int { return 29 << 10 }
	if got := GPUMemMiB(0); got != 29<<10/4 {
		t.Fatalf("default %d", got)
	}
	if got := GPUMemMiB(3000); got != 3000 {
		t.Fatalf("set %d", got)
	}
	hostMemMiB = func() int { return 0 }
	if got := GPUMemMiB(0); got != gpuMemMinMiB {
		t.Fatalf("unknown host %d", got)
	}
	for mib, want := range map[int]int{1: 256, 256: 256, 257: 512, 6000: 8192, 7424: 8192, 8192: 8192, 16385: 32768} {
		if got := gpuHostmemMiB(mib); got != want || got < mib || got&(got-1) != 0 {
			t.Errorf("hostmem(%d) = %d, want %d", mib, got, want)
		}
	}
	a := strings.Join(gpuArgs("/r", "/dev/dri/renderD128", 7424), " ")
	if !strings.Contains(a, "hostmem=8192M,drm-mem-limit=7424M,") {
		t.Fatal(a)
	}
}

// A kernel without Landlock (Proxmox: not among its LSMs): confine warns
// and runs QEMU with seccomp only, instead of refusing the GPU machine.
func TestGPUQemuCmdNoLandlock(t *testing.T) {
	old, oldNeed := confineExe, gpuNeedLandlock
	t.Cleanup(func() { confineExe, gpuNeedLandlock = old, oldNeed })
	confineExe = func() (string, error) { return "/bin/vmchamp", nil }
	gpuNeedLandlock = func() bool { return false }
	dir := t.TempDir()
	spec := VMSpec{RuntimeDir: "/r", MachineDir: dir, GPU: GPUNative, GPUNode: "/dev/dri/renderD128", Disks: []VMDisk{{Path: dir + "/none.raw"}}}
	cmd, err := gpuQemuCmd(spec, "/q/qemu", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmd.Args, "--need-landlock") || cmd.Args[1] != "internal" || cmd.Args[2] != "confine" {
		t.Fatalf("%q", cmd.Args)
	}
}
