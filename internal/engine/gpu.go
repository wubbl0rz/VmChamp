package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The setting gpu of a vm machine: GPUOff (the default, no GPU) or
// GPUNative: a virtio-gpu with DRM native context on the host's AMD render
// node (virglrenderer in QEMU, no host Mesa), its screen shown through
// QEMU's D-Bus display by vmchamp's own viewer (start --desktop). Linux
// hosts only (gpu_linux.go).
const (
	GPUOff    = "off"
	GPUNative = "native"
)

// GPUModes are the values of the setting gpu.
var GPUModes = []string{GPUOff, GPUNative}

// ParseGPU is the setting gpu's value: "" for off (also "", no key).
func ParseGPU(v string) (string, error) {
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "", GPUOff:
		return "", nil
	case GPUNative:
		return v, nil
	}
	return "", fmt.Errorf("%q is not a gpu mode: %s", v, strings.Join(GPUModes, ", "))
}

// Files of a GPU machine's runtime dir.
const (
	// displayQMPFile is a fourth QMP socket, for the viewer's hand-off
	// (GPUAttach): add_client may come while Stop's socket is busy.
	displayQMPFile = "qmp-display.sock"
)

// GPU memory: what a native-context guest allocates on the host's GPU
// (VRAM and GTT, i.e. host RAM) is bounded neither by the guest's memory
// nor by QEMU's cgroup (docs/notes/gpuhang-2026-12-17.md: an 8 GiB guest
// took 16.6 GiB and the host OOM killer ended QEMU). So every GPU machine
// has a budget, counted per buffer in virglrenderer (QEMU's drm-mem-limit,
// our patch): an allocation above it fails in the guest (ENOMEM).
const (
	// gpuMemDefaultDiv: without the setting gpu_memory, a quarter of the
	// host's memory.
	gpuMemDefaultDiv = 4
	// GPUMemMinMiB is the least budget (a desktop needs a few hundred MiB).
	GPUMemMinMiB = 512
)

// GPUMemMiB is the GPU memory budget of a machine whose setting
// gpu_memory is set (MiB; 0: the default, a quarter of the host's memory).
func GPUMemMiB(set int) int {
	if set > 0 {
		return set
	}
	return GPUMemDefaultMiB(hostMemMiB())
}

// GPUMemDefaultMiB is the GPU memory budget without the setting
// gpu_memory on a host of hostMiB memory: a quarter, at least
// GPUMemMinMiB.
func GPUMemDefaultMiB(hostMiB int) int {
	return max(GPUMemMinMiB, hostMiB/gpuMemDefaultDiv)
}

// gpuHostmemMiB is the size of the virtio-gpu's host-visible window (blob
// resources the guest maps; a BAR, a power of two, only what is used is
// backed) for a budget of mib: at least the budget, so the budget refuses
// an allocation before the window overflows (an overflow leaves the guest
// program in an unkillable wait; gpuhang §3).
func gpuHostmemMiB(mib int) int {
	h := 256
	for h < mib {
		h *= 2
	}
	return h
}

// gpuArgs are qemu's arguments of a GPU machine: the render node (node,
// a path: QEMU opens it anew for each guest GPU context, as each needs an
// open file of its own, i.e. its own GPU address space on the host;
// gpudesk 2026-12-17: one shared fd made two guest processes' buffers
// clash), the virtio-gpu with DRM native context only
// (no virgl/OpenGL on the host, no Venus), keyboard and tablet for the
// viewer, the D-Bus display for one viewer at a time over a socket
// vmchamp hands it (p2p; dmabufs passed as they are, no EGL in QEMU) and
// the QMP socket of that hand-off.
func gpuArgs(run, node string, memMiB int) []string {
	mem := strconv.Itoa(memMiB) + "M"
	hostmem := strconv.Itoa(gpuHostmemMiB(memMiB)) + "M"
	return []string{
		"-device", "virtio-gpu-gl-pci,id=gpu,drm_native_context=on,blob=on,hostmem=" + hostmem + ",drm-mem-limit=" + mem + ",xres=1920,yres=1080,drm-rendernode=" + qemuOpt(node),
		"-device", "virtio-keyboard-pci",
		"-device", "virtio-tablet-pci",
		"-display", "dbus,p2p=on,gl=off,dmabuf=on",
		"-qmp", "unix:" + run + "/" + displayQMPFile + ",server=on,wait=off",
	}
}

// QemuConfine is the Landlock profile of the confined qemu of spec s (a GPU
// machine: the render node sits in QEMU, security audit VM-F2): rw only its
// runtime dir (sockets, pidfile, the host key disk), its writable disks (the
// root overlay, as files), the console log without consoled, /dev/kvm and the
// one render node (no other device of /dev/dri); read only the kernel, the
// initrd, read-only disks, the backing files (base, feature layers), the ROMs
// (data) and the sysfs libdrm reads about the GPU. Nothing else of the machine
// dir: not machine.json, no new file (audit F2). It refuses to run without Landlock.
func QemuConfine(s VMSpec, backing []string, data string) ConfineProfile {
	p := ConfineProfile{RW: []string{s.RuntimeDir}, NeedLandlock: true}
	inRun := func(f string) bool { return strings.HasPrefix(f, s.RuntimeDir+"/") }
	rw := func(f string) {
		if f != "" && !inRun(f) && !slices.Contains(p.RW, f) {
			p.RW = append(p.RW, f)
		}
	}
	ro := func(f string) {
		if f != "" && !inRun(f) && !slices.Contains(p.RW, f) && !slices.Contains(p.RO, f) {
			p.RO = append(p.RO, f)
		}
	}
	for _, d := range s.Disks {
		if !d.ReadOnly {
			rw(d.Path)
		}
	}
	if !s.ConsoleCap {
		rw(s.ConsoleLog) // made by gpuQemuCmd: no right to create files
	}
	rw("/dev/kvm")
	rw(s.GPUNode)
	ro(s.Kernel)
	ro(s.Initrd)
	for _, d := range s.Disks {
		if d.ReadOnly {
			ro(d.Path)
		}
	}
	for _, b := range backing {
		ro(b)
	}
	ro(data)
	p.RO = append(p.RO, gpuSysfs...)
	return p
}

// gpuSysfs is what libdrm reads to know the render node's device
// (drmGetDevice2: /sys/dev/char/M:m -> the PCI device's files).
var gpuSysfs = []string{"/sys/dev/char", "/sys/devices", "/sys/bus/pci"}

// qemuConfineArgs runs qemu (bin, args) under confine with profile p.
func qemuConfineArgs(p ConfineProfile, bin string, args []string) []string {
	a := append([]string{"internal", "confine"}, p.Flags()...)
	a = append(a, "--", bin)
	return append(a, args...)
}

// gpuQemuCmd is qemu (bin, args) of the GPU machine spec: under
// vmchamp's confine (QemuConfine; Landlock required), with its render
// node spec.GPUNode.
func gpuQemuCmd(spec VMSpec, bin, data string, args []string) (*exec.Cmd, error) {
	exe, err := confineExe()
	if err != nil {
		return nil, err
	}
	var backing []string
	for _, d := range spec.Disks {
		if d.Format != FormatQcow2 {
			continue
		}
		fs, err := backingFiles(d.Path)
		if err != nil {
			return nil, fmt.Errorf("the disk %s: %w", d.Path, err)
		}
		backing = append(backing, fs...)
	}
	if !spec.ConsoleCap {
		// QEMU may write the console log but not create it.
		f, err := os.OpenFile(spec.ConsoleLog, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			return nil, err
		}
		f.Close()
	}
	p := QemuConfine(spec, backing, data)
	// Without Landlock in the kernel confine warns and goes on (seccomp
	// stays); CheckGPU told the user before the start.
	p.NeedLandlock = gpuNeedLandlock()
	cmd := exec.Command(exe, qemuConfineArgs(p, bin, args)...)
	cmd.Dir = "/"
	return cmd, nil
}

// gpuNeedLandlock: QEMU refuses to run unconfined where the kernel has
// Landlock (a failure there is a bug, not a host without it); tests
// replace it.
var gpuNeedLandlock = landlockAvailable

// GPURenderNode is the render node a GPU machine gets (gpuNode; tests
// replace it).
var GPURenderNode = func() (string, error) {
	n, err := gpuNode()
	return n.Path, err
}

// backingFiles are the files below the machine's root overlay (its
// qcow2 chain without the overlay itself), as absolute paths.
func backingFiles(root string) ([]string, error) {
	chain, err := DiskChain(root)
	if err != nil {
		return nil, err
	}
	var fs []string
	for i, l := range chain {
		if i == 0 {
			continue
		}
		p := l.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(root), p)
		}
		fs = append(fs, p)
	}
	return fs, nil
}
