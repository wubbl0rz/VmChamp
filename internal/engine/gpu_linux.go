package engine

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// amdVendor is the PCI vendor id of AMD's GPUs: the only DRM native
// context vmchamp offers (virglrenderer's amdgpu; guest Mesa amdgpu-virtio).
const amdVendor = "0x1002"

// gpuSysRoot and gpuDevRoot are where render nodes are looked up; tests
// change them.
var gpuSysRoot, gpuDevRoot = "/sys/class/drm", "/dev/dri"

// RenderNode is a host render node vmchamp can give a GPU machine.
type RenderNode struct {
	Path   string // /dev/dri/renderD128
	Vendor string // PCI vendor id, e.g. 0x1002
	Driver string // the kernel driver, e.g. amdgpu
}

// renderNodes are the host's render nodes, sorted by name.
func renderNodes() []RenderNode {
	ms, _ := filepath.Glob(filepath.Join(gpuSysRoot, "renderD*"))
	slices.Sort(ms)
	var ns []RenderNode
	for _, m := range ms {
		n := RenderNode{Path: filepath.Join(gpuDevRoot, filepath.Base(m))}
		if b, err := os.ReadFile(filepath.Join(m, "device", "vendor")); err == nil {
			n.Vendor = strings.TrimSpace(string(b))
		}
		if l, err := os.Readlink(filepath.Join(m, "device", "driver")); err == nil {
			n.Driver = filepath.Base(l)
		}
		ns = append(ns, n)
	}
	return ns
}

// gpuNode picks the render node of a GPU machine: the first AMD one
// (amdgpu), with a reason when there is none.
func gpuNode() (RenderNode, error) {
	n, why := gpuNodeWhy()
	if why != "" {
		return RenderNode{}, errors.New("gpu native: " + why + ": gpu = off")
	}
	return n, nil
}

// gpuNodeWhy is gpuNode with the reason alone ("no GPU render node
// (/dev/dri/renderD*)"), "" when there is a node.
func gpuNodeWhy() (RenderNode, string) {
	ns := renderNodes()
	if len(ns) == 0 {
		return RenderNode{}, "this host has no GPU render node (/dev/dri/renderD*)"
	}
	for _, n := range ns {
		if n.Vendor == amdVendor && n.Driver == "amdgpu" {
			return n, ""
		}
	}
	var seen []string
	for _, n := range ns {
		seen = append(seen, filepath.Base(n.Path)+" "+cmp.Or(n.Driver, "?"))
	}
	return RenderNode{}, "no AMD GPU (amdgpu), this host has " + strings.Join(seen, ", ")
}

// NoGPUReason says what this host lacks for gpu native (no render node,
// no supported driver), or "": settings refuse the mode with it, as
// backend vm without KVM (NoVMsReason). That the user may open the node
// is start's check (CheckGPU): a group fixes it.
func NoGPUReason() string {
	_, why := gpuNodeWhy()
	return why
}

// CheckGPU tells whether this host can start a machine with gpu mode
// (ParseGPU's value; "" none): an AMD render node the user may open.
// warn is set when QEMU will run without Landlock's file limit: a kernel
// without it, or one that has it but not among its active LSMs (Proxmox:
// lsm= without landlock); seccomp and QEMU's own sandbox stay.
func CheckGPU(mode string) (warn string, err error) {
	if mode == "" {
		return "", nil
	}
	n, err := gpuNode()
	if err != nil {
		return "", err
	}
	if err := unix.Access(n.Path, unix.R_OK|unix.W_OK); err != nil {
		return "", fmt.Errorf("gpu native: your user may not open %s (%v): add it to the group render, then log in again", n.Path, err)
	}
	if !landlockAvailable() {
		return "gpu native: this kernel runs without Landlock (not in /sys/kernel/security/lsm): QEMU, which holds the GPU, can open any file of yours", nil
	}
	return "", nil
}

// landlockAvailable tells whether the kernel has Landlock.
func landlockAvailable() bool {
	_, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return e == 0
}
