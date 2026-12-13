package engine

var hostHypervisor hypervisor = qemu{}

// VMsHere: this system has a vm backend, whether or not this host can run it.
const VMsHere = true

// NoVMs says in a few words why a host that runs no vms does not.
const NoVMs = "no usable /dev/kvm"

// VMsHint is how a host gets vms, "" if it cannot.
const VMsHint = "make /dev/kvm usable"

// NoMachinesHint tells a host with no engine and no usable KVM how to get one.
const NoMachinesHint = "install Docker or Podman, or make /dev/kvm usable (VT-x/AMD-V on in the firmware, sudo modprobe kvm_intel or kvm_amd, your user in group kvm)"
