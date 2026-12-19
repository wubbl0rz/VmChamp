package engine

import "runtime"

// guestArch is what differs between a vm guest's kernels by architecture.
type guestArch struct {
	// cmdline goes into every boot's kernel command line: the serial
	// console, and how a panic ends the vm where there is no pvpanic.
	cmdline string
	// bootstrapModules are loaded by the bootstrap's Init with their deps.
	bootstrapModules []string
	// builderInitrd go into the builder's own initrd (MODULES=list).
	builderInitrd []string
	// builderPoweroff: the builder's kernel has no driver for the
	// hypervisor's power button, so the builder is asked over ssh to power off.
	builderPoweroff bool
}

// guestArches by GOARCH. amd64's lists are part of BuilderRev: a change
// makes every host bootstrap its builder anew.
var guestArches = map[string]guestArch{
	"amd64": {
		cmdline: "console=ttyS0",
		// pvpanic makes a guest panic end the VM (-action panic=shutdown).
		bootstrapModules: []string{"virtio_pci", "virtio_blk", "virtio_net", "ext4", "pvpanic_pci"},
		builderInitrd: []string{
			"virtio_pci", "virtio_blk", "virtio_net", "virtio_console", "ext4", "virtiofs", "vsock", "vmw_vsock_virtio_transport",
		},
	},
	"arm64": {
		// The PL011, built into the distros' kernels, so it shows a boot
		// from its start (libkrun's hvc0 needs virtio_mmio loaded first).
		// Debian's cloud kernel has no pvpanic: a panic reboots, and the
		// hypervisor ends the vm at a reboot.
		cmdline: "console=ttyAMA0 panic=1",
		// libkrun's virtio devices are on MMIO, not PCI.
		bootstrapModules: []string{"virtio_pci", "virtio_mmio", "virtio_blk", "virtio_net", "ext4"},
		builderInitrd: []string{
			"virtio_pci", "virtio_mmio", "virtio_blk", "virtio_net", "virtio_console", "ext4", "virtiofs", "vsock", "vmw_vsock_virtio_transport",
		},
		// libkrun's is a key on a GPIO; Debian's cloud kernel has no gpio_keys.
		builderPoweroff: true,
	},
}

// hostGuest is the guest architecture of the host's own vms (and the
// builder's).
var hostGuest = guestArches[runtime.GOARCH]

// guestOf is the guest architecture of a vm of the GOARCH arch ("" the
// host's; emulate.go).
func guestOf(arch string) guestArch { return guestArches[MachineArch(arch)] }
