package engine

var hostHypervisor hypervisor = qemu{}

// VMsHere: this system has a vm backend, whether or not this host can run it.
const VMsHere = true

// NoVMs says in a few words why a host that runs no vms does not.
const NoVMs = "no usable /dev/kvm"

// VMsHint is how a host gets vms, "" if it cannot.
const VMsHint = "make /dev/kvm usable"
