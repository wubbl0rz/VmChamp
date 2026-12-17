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
	ns := renderNodes()
	if len(ns) == 0 {
		return RenderNode{}, errors.New("gpu native: this host has no GPU render node (/dev/dri/renderD*)")
	}
	for _, n := range ns {
		if n.Vendor == amdVendor && n.Driver == "amdgpu" {
			return n, nil
		}
	}
	var seen []string
	for _, n := range ns {
		seen = append(seen, filepath.Base(n.Path)+" "+cmp.Or(n.Driver, "?"))
	}
	return RenderNode{}, fmt.Errorf("gpu native needs an AMD GPU (amdgpu); this host has %s: gpu = off", strings.Join(seen, ", "))
}

// CheckGPU tells whether this host can start a machine with gpu mode
// (ParseGPU's value; "" none): an AMD render node the user may open, and
// Landlock (QEMU runs confined then).
func CheckGPU(mode string) error {
	if mode == "" {
		return nil
	}
	n, err := gpuNode()
	if err != nil {
		return err
	}
	if err := unix.Access(n.Path, unix.R_OK|unix.W_OK); err != nil {
		return fmt.Errorf("gpu native: your user may not open %s (%v): add it to the group render, then log in again", n.Path, err)
	}
	if !landlockAvailable() {
		return errors.New("gpu native: this kernel has no Landlock (5.13+), which a GPU machine's QEMU runs under")
	}
	return nil
}

// openGPU opens the render node of a GPU machine for QEMU (gpuRenderFd).
func openGPU() (*os.File, error) {
	n, err := gpuNode()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(n.Path, os.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("gpu native: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR {
		f.Close()
		return nil, fmt.Errorf("gpu native: %s is no device", n.Path)
	}
	return f, nil
}

// landlockAvailable tells whether the kernel has Landlock.
func landlockAvailable() bool {
	_, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return e == 0
}
