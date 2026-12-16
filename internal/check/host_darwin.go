package check

import (
	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// hostItems are Host's items on macOS (macItems): no /dev/kvm, kernel,
// Landlock or vm backend rows, as machines are containers here so far.
func hostItems(e *Env) []Item {
	var h macHost
	h.version, _ = unix.Sysctl("kern.osproductversion")
	h.chip, _ = unix.Sysctl("machdep.cpu.brand_string")
	h.mem, _ = unix.SysctlUint64("hw.memsize")
	h.hv, h.hvErr = unix.SysctlUint32("kern.hv_support")
	return append(macItems(h), viewerItem(engine.LookViewerTool()))
}
