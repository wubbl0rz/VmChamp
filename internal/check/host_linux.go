package check

import "github.com/wubbl0rz/VmChamp/internal/engine"

// builderLabel is the builder VM in checks, vmToolsPart the cache of what
// runs vms.
const builderLabel, vmToolsPart = "qemu builder", "qemu"

// startDocker is how to start the default engine.
const startDocker = "sudo systemctl start docker"

// hypervisorItems are what runs vms here, /dev/kvm and nested, and the
// kernel with its Landlock.
func hypervisorItems() []Item {
	return []Item{kvmHere(), nestedItem(readNested("/sys/module")), kernelItem(kernelRelease()), landlockItem(engine.LandlockABI())}
}

func kvmHere() Item {
	st := statKVM("/dev/kvm")
	st.container = inContainer("/")
	return kvmItem(st)
}

// vmToolItems are what the vm backend runs: its tools, virtiofsd's sandbox.
func vmToolItems(e *Env, vm bool) []Item {
	items := append(vmItems(engine.DetectVMHost(), vm),
		sandboxItem(engine.VirtiofsdSandbox, engine.CheckUserns(ctxOf(e), false), engine.HasLandlock(), vm))
	if b := engine.EmulatorBrief(); b != "" {
		// Machines of another arch (setting arch): only when built in.
		items = append(items, Item{Status: Info, Label: "emulator", Brief: b})
	}
	return items
}

// vmProjectItems are what a vm project's machine needs of the host, run
// concurrently (ForProject).
func vmProjectItems(e *Env) []func() []Item {
	return []func() []Item{
		func() []Item { return []Item{kvmHere()} },
		func() []Item {
			return []Item{sandboxItem(engine.VirtiofsdSandbox, engine.CheckUserns(ctxOf(e), false), engine.HasLandlock(), true)}
		},
	}
}
