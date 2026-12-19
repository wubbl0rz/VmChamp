# The devices the vm backend uses on aarch64 (the virt machine), nothing
# else: the emulator for arm64 machines on an amd64 host (TCG, stage
# qemu-tcg) and a KVM build for arm64 hosts (not built yet).
CONFIG_ARM_VIRT=y
CONFIG_VIRTIO_PCI=y
CONFIG_VIRTIO_BLK=y
CONFIG_VIRTIO_NET=y
CONFIG_VHOST_USER_FS=y
CONFIG_VHOST_USER_VSOCK=y
CONFIG_PVPANIC_PCI=y
CONFIG_PCIE_PORT=y
CONFIG_VIRTIO_BALLOON=y
# The USB controller for passed-through host devices (usb-host): only
# machines with devices set get one.
CONFIG_USB_XHCI_PCI=y
