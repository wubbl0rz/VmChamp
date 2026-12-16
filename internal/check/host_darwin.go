package check

import (
	"runtime"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// builderLabel is the builder VM in checks, vmToolsPart the cache of what
// runs vms.
const builderLabel, vmToolsPart = "vm builder", "vm helper"

// startDocker is how to start the default engine.
const startDocker = "start Docker Desktop, or colima start"

// hypervisorItems are what runs vms here, the macOS version, and the Linux
// vmchamp every machine runs, a container too.
func hypervisorItems() []Item {
	ok, err := engine.HVFSupport()
	release, _ := unix.Sysctl("kern.osproductversion")
	chip, _ := unix.Sysctl("machdep.cpu.brand_string")
	lack := ""
	if runtime.GOARCH != "arm64" {
		lack = engine.NoVMsReason()
	}
	return []Item{chipItem(chip), hvfItem(ok, err, lack), macOSItem(release), linuxBinItem(engine.HasGuestBinary())}
}

// hvfItem is Hypervisor.framework: whether this Mac has it (err: the kernel
// does not say) and why no vms run here all the same (lack). All Info:
// nothing the user can change, and machines can be containers.
func hvfItem(ok bool, err error, lack string) Item {
	it := Item{Status: Info, Label: "hypervisor", Brief: "hvf"}
	switch {
	case err != nil:
		it.Brief = "unknown"
		it.Detail = "macOS does not say whether this Mac can run vms: " + err.Error()
	case !ok:
		it.Brief = "none"
		it.Detail = "this Mac offers no Hypervisor.framework: machines can only be containers"
	case lack == "":
		it.Status = OK
	}
	if lack != "" {
		it.Brief += " · " + lack
	}
	return it
}

// chipItem is the Mac's chip, as "Apple M4".
func chipItem(chip string) Item {
	return Item{Status: Info, Label: "chip", Brief: strings.TrimSpace(chip)}
}

func macOSItem(release string) Item {
	it := Item{Status: Info, Label: "kernel"}
	if release != "" {
		it.Brief = "macOS " + release
	}
	return it
}

func linuxBinItem(has bool) Item {
	if has {
		return Item{Status: OK, Label: "vmchamp binary"}
	}
	return Item{Status: Warn, Label: "vmchamp binary", Detail: "no Linux vmchamp built in, which machines run: none can start",
		Hint: "build it with ./build.sh"}
}

// vmToolItems is the vm backend's helper.
func vmToolItems(*Env, bool) []Item {
	path, source, version, err := engine.LookKrunTool()
	return []Item{krunItem(path, source, version, err)}
}

func krunItem(path, source, version string, err error) Item {
	it := Item{Status: Info, Label: "vm helper"}
	switch {
	case err != nil && source == "":
		it.Brief, it.Detail = "none", err.Error()
		// An Intel Mac's vmchamp never has one.
		if runtime.GOARCH == "arm64" {
			it.Status = Warn
		}
	case err != nil:
		it.Status, it.Detail = Fail, err.Error()
	case version == "":
		it.Brief = path + " (" + source + ")"
	default:
		it.Status = OK
		it.Brief = "libkrun " + version + " (" + source + ")"
	}
	return it
}

// vmProjectItems says why a vm project's machine does not run here.
func vmProjectItems(*Env) []func() []Item {
	return []func() []Item{func() []Item {
		why := engine.NoVMsReason()
		if why == "" {
			return nil
		}
		return []Item{{Status: Fail, Label: "vm backend", Detail: why, Hint: "vmchamp setup · pick the container backend"}}
	}}
}
