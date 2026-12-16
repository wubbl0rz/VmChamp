package check

import (
	"strconv"
	"strings"
)

// VirtLabel is the label of the macOS row on the hypervisor
// (kern.hv_support); on Linux "/dev/kvm" says the same.
const VirtLabel = "virtualization"

// macHost is what hostItems reads on macOS with sysctl; here, apart
// from the reads, so it is tested on any host.
type macHost struct {
	version string // kern.osproductversion, e.g. 27.2.1
	chip    string // machdep.cpu.brand_string, e.g. Apple M4
	mem     uint64 // hw.memsize, in bytes
	hv      uint32 // kern.hv_support: 1 if Hypervisor.framework works
	hvErr   error  // of reading kern.hv_support
}

// macItems are the host rows on macOS: os, version, chip, cpus, memory
// and the hypervisor. The vm backend does not run on macOS yet: with a
// hypervisor machines are containers (in the engine's VM); without one
// no engine VM (Colima, OrbStack, Docker Desktop) starts here.
func macItems(h macHost) []Item {
	items := []Item{osItem()}
	if v := strings.TrimSpace(h.version); v != "" {
		items = append(items, Item{Status: Info, Label: "macos", Brief: "macOS " + v})
	}
	if c := strings.TrimSpace(h.chip); c != "" {
		items = append(items, Item{Status: Info, Label: "chip", Brief: c})
	}
	items = append(items, cpusItem(), memItem(int64(h.mem)))
	virt := Item{Status: Info, Label: VirtLabel}
	switch {
	case h.hvErr != nil:
		virt.Detail = "kern.hv_support unreadable · " + h.hvErr.Error()
	case h.hv == 1:
		virt.Brief = "hypervisor, machines are containers so far"
	default:
		virt.Status = Warn
		virt.Detail = "no hypervisor here, so container engines cannot start their VM · kern.hv_support " + strconv.FormatUint(uint64(h.hv), 10)
		virt.Hint = "run vmchamp on a Mac itself, or in a VM with nested virtualization"
	}
	return append(items, virt)
}
