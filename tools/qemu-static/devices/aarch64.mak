# The devices the vm backend would use on aarch64 (the virt machine),
# nothing else. Not built or booted yet.
CONFIG_ARM_VIRT=y
CONFIG_VIRTIO_PCI=y
CONFIG_VIRTIO_BLK=y
CONFIG_VIRTIO_NET=y
CONFIG_VHOST_USER_FS=y
CONFIG_VHOST_USER_VSOCK=y
CONFIG_PVPANIC_PCI=y
CONFIG_PCIE_PORT=y
CONFIG_VIRTIO_BALLOON=y
