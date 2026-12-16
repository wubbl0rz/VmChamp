package check

import (
	"os"
	"os/user"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// hostItems are Host's items on Linux: /dev/kvm, nested virtualization,
// the kernel, Landlock, vmchamp's system files, the vnc viewer and what
// the vm backend needs.
func hostItems(e *Env) []Item {
	items := []Item{osItem(), cpusItem(), memItem(runcfg.HostMemory())}
	kvm := statKVM("/dev/kvm")
	kvm.container = inContainer("/")
	items = append(items, kvmItem(kvm))
	items = append(items, nestedItem(readNested("/sys/module")))
	items = append(items, kernelItem(kernelRelease()), landlockItem(engine.LandlockABI()))
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	items = append(items, systemFileItems(readFile, name, settings.SavedDeviceSpecs())...)
	items = append(items, viewerItem(engine.LookViewerTool()))
	// For a vm project, as Info without a project (vm is the default),
	// else only verbose: qemu -version takes time.
	if vm := e != nil && e.Backend == engine.BackendVM; vm || e == nil || e.Backend == "" || e.Verbose {
		items = append(items, vmItems(engine.DetectVMHost(), vm)...)
		items = append(items, sandboxItem(engine.VirtiofsdSandbox, engine.CheckUserns(ctxOf(e), false), engine.HasLandlock(), vm))
	}
	return items
}
