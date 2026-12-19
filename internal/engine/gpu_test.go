package engine

import (
	"path/filepath"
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
	s := VMSpec{Disks: []VMDisk{{Path: "d"}}, RuntimeDir: "/r", GPU: GPUNative, GPUMemMiB: 6000, GPUNode: "/dev/dri/renderD128"}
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
	ok := VMSpec{Name: "a", CPUs: 1, MemMiB: 512, Kernel: "k", Initrd: "i", Disks: []VMDisk{{Path: "d"}}, RuntimeDir: "/r", ConsoleLog: "/c", GPU: GPUNative, GPUMemMiB: 512, GPUNode: "/dev/dri/renderD128"}
	if err := checkSpec(ok); err != nil {
		t.Fatal(err)
	}
	bad := ok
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
	spec := VMSpec{RuntimeDir: "/r", ConsoleCap: true, GPU: GPUNative, GPUNode: "/dev/dri/renderD129", Kernel: dir + "/kernel", Initrd: dir + "/initrd", Disks: []VMDisk{{Path: dir + "/none.raw"}}}
	cmd, err := gpuQemuCmd(spec, "/q/qemu", "/q/share", []string{"-name", "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/bin/vmchamp", "internal", "confine", "--need-landlock", "--rw", "/r", "--rw", dir + "/none.raw", "--rw", "/dev/kvm", "--rw", "/dev/dri/renderD129",
		"--ro", dir + "/kernel", "--ro", dir + "/initrd", "--ro", "/q/share", "--ro", "/sys/dev/char", "--ro", "/sys/devices", "--ro", "/sys/bus/pci", "--", "/q/qemu", "-name", "x"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("argv\n%q\nwant\n%q", cmd.Args, want)
	}
	if len(cmd.ExtraFiles) != 0 || strings.Contains(strings.Join(cmd.Args, " "), "--rw /dev/dri ") {
		t.Fatalf("more than the render node: %q %v", cmd.Args, cmd.ExtraFiles)
	}
}

func TestQemuConfineBacking(t *testing.T) {
	s := VMSpec{RuntimeDir: "/r", GPUNode: "/dev/dri/renderD128", ConsoleCap: true, Disks: []VMDisk{{Path: "/m/root.qcow2"}, {Path: "/r/hostkey.raw", ReadOnly: true}}}
	p := QemuConfine(s, []string{"/m/layer.qcow2", "/b/root.raw", "/b/root.raw", ""}, "")
	if !slices.Equal(p.RO, append([]string{"/m/layer.qcow2", "/b/root.raw"}, gpuSysfs...)) || !p.NeedLandlock || p.NoConnect {
		t.Fatalf("%+v", p)
	}
}

// gpuTestSpec is the boot of a GPU machine in dir, as vmSpecOf makes it.
func gpuTestSpec(t *testing.T, dir, run string) VMSpec {
	old := GPURenderNode
	t.Cleanup(func() { GPURenderNode = old })
	GPURenderNode = func() (string, error) { return "/dev/dri/renderD128", nil }
	s := &vmState{Name: "g", CPUs: 2, MemMiB: 2048, GPU: GPUNative, Balloon: true, USB: true}
	spec, err := vmSpecOf(s, dir, run, "k", "r", "/c/guestbin/ab")
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// covers: path p is entry e or below the dir e.
func covers(e, p string) bool { return p == e || strings.HasPrefix(p, strings.TrimSuffix(e, "/")+"/") }

// TestQemuConfineStateNotWritable (audit F2): a GPU machine's qemu writes
// neither machine.json (a new mount there would share the user's home at the
// next start) nor anything new in the machine dir.
func TestQemuConfineStateNotWritable(t *testing.T) {
	dir, run := "/m/g", "/r/g"
	spec := gpuTestSpec(t, dir, run)
	p := QemuConfine(spec, []string{dir + "/layer.qcow2", "/b/root.qcow2"}, "/q/share")
	state := filepath.Join(dir, vmStateFile)
	for _, e := range p.RW {
		if covers(e, state) || covers(e, dir) {
			t.Errorf("rw %s covers %s or the machine dir", e, state)
		}
	}
	for _, e := range p.RO {
		if covers(e, dir) {
			t.Errorf("ro %s covers the whole machine dir", e)
		}
	}
}

// TestQemuConfineCoversArgs: every path in a GPU machine's qemu argv is in
// the confine: what qemu writes rw, the sockets it listens on in an rw dir,
// all else readable; only sockets it connects to need no rule.
func TestQemuConfineCoversArgs(t *testing.T) {
	dir, run := "/m/g", "/r/g"
	for _, capped := range []bool{true, false} {
		spec := gpuTestSpec(t, dir, run)
		spec.ConsoleCap = capped
		p := QemuConfine(spec, []string{dir + "/layer.qcow2"}, "/q/share")
		in := func(list []string, path string, dirOnly bool) bool {
			return slices.ContainsFunc(list, func(e string) bool { return (!dirOnly && e == path) || covers(e+"/", path) })
		}
		args := append([]string{"-L", "/q/share"}, qemuArgs(spec, "AuthenticAMD")...)
		n := 0
		for i := 0; i < len(args); i++ {
			if args[i] == "-append" {
				i++
				continue
			}
			opt, v := "", args[i]
			if i > 0 {
				opt = args[i-1]
			}
			v = strings.ReplaceAll(v, ",,", "\x00")
			parts := strings.Split(v, ",")
			listen := slices.Contains(parts, "server=on")
			connect := slices.Contains(parts, "server=off") || (opt == "-chardev" && strings.HasPrefix(v, "socket,") && !listen)
			readonly := slices.Contains(parts, "readonly=on")
			for _, part := range parts {
				part = strings.ReplaceAll(part, "\x00", ",")
				path := part
				if k, val, ok := strings.Cut(part, "="); ok && !strings.HasPrefix(k, "/") {
					path = val
				}
				for _, pre := range []string{"unix:", "file:"} {
					path = strings.TrimPrefix(path, pre)
				}
				if !strings.HasPrefix(path, "/") {
					continue
				}
				n++
				switch {
				case listen || opt == "-pidfile":
					if !in(p.RW, path, true) {
						t.Errorf("console cap %v: %s %s: qemu creates %s, no rw dir has it", capped, opt, args[i], path)
					}
				case connect:
				case opt == "-drive" && !readonly, opt == "-serial", path == spec.GPUNode:
					if !in(p.RW, path, false) {
						t.Errorf("console cap %v: %s %s: qemu writes %s, not rw", capped, opt, args[i], path)
					}
				default:
					if !in(p.RW, path, false) && !in(p.RO, path, false) {
						t.Errorf("console cap %v: %s %s: qemu reads %s, not in the confine", capped, opt, args[i], path)
					}
				}
			}
		}
		if n < 10 {
			t.Fatalf("only %d paths in %q", n, args)
		}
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
	spec := VMSpec{RuntimeDir: "/r", ConsoleCap: true, GPU: GPUNative, GPUNode: "/dev/dri/renderD128", Disks: []VMDisk{{Path: dir + "/none.raw"}}}
	cmd, err := gpuQemuCmd(spec, "/q/qemu", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmd.Args, "--need-landlock") || cmd.Args[1] != "internal" || cmd.Args[2] != "confine" {
		t.Fatalf("%q", cmd.Args)
	}
}
