# The devices the vm backend uses on x86_64 (qemuArgs), nothing else.
CONFIG_Q35=y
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
# The GPU: virtio-gpu-pci and virtio-gpu-gl-pci (with virglrenderer: the
# DRM native context), and the viewer's virtio-keyboard-pci and
# virtio-tablet-pci: only machines with a GPU get them. Not
# CONFIG_VIRTIO_VGA: it needs the VGA code, which is not built.
CONFIG_VIRTIO_GPU=y
CONFIG_VIRTIO_INPUT=y
