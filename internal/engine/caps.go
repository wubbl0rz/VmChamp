package engine

import (
	"fmt"
	"slices"
)

// Caps describe a backend's machines; code outside the backends asks
// these (Backend.Caps, CapsOf, Machine.Caps), never the backend's name.
type Caps struct {
	// Kind is a VM (own kernel, needs CanQEMU) or a container.
	Kind Kind
	// Sizes are the settings Resize changes on a stopped machine (a disk
	// only grows); none: the machine gets the host's. SizeNested is
	// /dev/kvm in the machine.
	Sizes SizeSet
	// Noun names a machine in messages: "vm", "container".
	Noun string
	// Aside qualifies Noun where it matters: "the host's kernel".
	Aside string
	// RevLabel records the backend revision Rev on a machine: an older
	// machine is recreated, a newer one refused. "" for none.
	RevLabel, Rev string
	// USB: a stopped machine takes or loses its USB controller (the setting
	// devices) by Resize, a running one its devices by SyncUSB.
	USB bool
	// Console: a serial console log file on the host (logs --console,
	// crash tail in status).
	Console bool
	// Output: the engine keeps the machine's init output, read via its
	// API (Output), like `docker logs`.
	Output bool
	// OwnClock: the machine has its own clock, which the bridge syncs.
	OwnClock bool
	// ClosedVia is how vmchamp reaches a machine in network closed.
	ClosedVia ClosedVia
	// ClosedNeeds is the host tool network closed needs (HasVsock); "" for
	// none.
	ClosedNeeds string
	// NetdApart: netd runs outside the machine and may be down while it
	// runs (Machine.NetdDown).
	NetdApart bool
	// Artifact is what machines, bases and feature layers are.
	Artifact Artifact
	// HostDisk: the root disk is a file in vmchamp's cache, so its size
	// shows (ls, status) and the cache's free space counts.
	HostDisk bool
	// HostGuestBin: the guest binary is the host's, shared in at boot
	// (MachinePaths.GuestBin).
	HostGuestBin bool
	// HostEngine: the machine is a container of an engine, needs it, and
	// that engine may hold other setups' machines (OwnMachine).
	HostEngine bool
}

// Artifact is what a backend's machines are made of.
type Artifact uint8

const (
	// ArtifactImage: an image of the machine's engine.
	ArtifactImage Artifact = iota + 1
	// ArtifactDisk: a builder-made disk (base or feature layer) under the
	// machine's own overlay.
	ArtifactDisk
)

// EngineCaps describe this run's container engine (EngineCapsOf); the
// zero value means rootful Docker.
type EngineCaps struct {
	Podman, Rootless bool
}

// RootlessPodman reports whether the engine is rootless Podman.
func (e EngineCaps) RootlessPodman() bool { return e.Podman && e.Rootless }

// Kind is what a backend's machines are.
type Kind uint8

const (
	KindVM Kind = iota + 1
	KindContainer
)

// String is "vm" or "container" (as in feature requires and InfoFile);
// "" for none.
func (k Kind) String() string {
	switch k {
	case KindVM:
		return "vm"
	case KindContainer:
		return "container"
	}
	return ""
}

// The size settings (settings' keys, SettingLabel's).
const (
	SizeCPUs    = "cpus"
	SizeMemory  = "memory"
	SizeDisk    = "disk"
	SizeNested  = "nested"
	SizeBalloon = "balloon"
)

// SizeSet are size settings (SizeCPUs, ...).
type SizeSet []string

// Has reports whether key is in z.
func (z SizeSet) Has(key string) bool { return slices.Contains(z, key) }

// ClosedVia is how a machine in NetClosed is reached.
type ClosedVia uint8

const (
	// ClosedVsock: its vsock device (needs ClosedNeeds' tool).
	ClosedVsock ClosedVia = iota + 1
	// ClosedExec: engine exec into a container with network "none".
	ClosedExec
)

// The caps of vm (on QEMU; hypervisor.caps) and docker.
var (
	vmCaps = Caps{
		Kind:         KindVM,
		Sizes:        SizeSet{SizeCPUs, SizeMemory, SizeDisk, SizeNested, SizeBalloon},
		Noun:         "vm",
		USB:          true,
		Console:      true,
		OwnClock:     true,
		ClosedVia:    ClosedVsock,
		ClosedNeeds:  vsockdName,
		Artifact:     ArtifactDisk,
		HostDisk:     true,
		HostGuestBin: true,
	}
	dockerCaps = Caps{
		Kind:       KindContainer,
		Noun:       "container",
		Aside:      containerAside(hostOS),
		RevLabel:   ContainerRevLabel,
		Rev:        ContainerRev,
		ClosedVia:  ClosedExec,
		NetdApart:  true,
		Output:     true,
		Artifact:   ArtifactImage,
		HostEngine: true,
	}
)

func (VMBackend) Caps() Caps     { return hyper.caps() }
func (DockerBackend) Caps() Caps { return dockerCaps }

// CapsOf are the caps of backend name; zero if unknown.
func CapsOf(name string) Caps {
	if b, err := BackendNamed(name); err == nil {
		return b.Caps()
	}
	return Caps{}
}

// BackendsWith are the names of the backends whose caps have has.
func BackendsWith(has func(Caps) bool) []string {
	var ns []string
	for _, b := range allBackends {
		if has(b.Caps()) {
			ns = append(ns, b.Name())
		}
	}
	return ns
}

// Caps are m's backend's caps.
func (m *Machine) Caps() Caps { return CapsOf(m.Backend) }

// Networks are the backend's network modes from open to closed; without
// ClosedNeeds' tool (tool false) there is no NetClosed.
func (c Caps) Networks(tool bool) []string {
	if c.ClosedNeeds != "" && !tool {
		return []string{NetAll, NetInternet, NetFiltered}
	}
	return []string{NetAll, NetInternet, NetFiltered, NetClosed}
}

// ClosedNeeds is the shared message ("closed needs vhost-device-vsock")
// when network closed lacks its tool on backend; "" if it works.
func ClosedNeeds(backend string, tool bool) string {
	if c := CapsOf(backend); c.ClosedNeeds != "" && !tool {
		return NetClosed + " needs " + c.ClosedNeeds
	}
	return ""
}

// NetworkOK fails if network is closed and its tool is missing here.
func NetworkOK(backend, network string) error {
	if IsolatedNetwork(network) {
		if n := ClosedNeeds(backend, HasVsock()); n != "" {
			return fmt.Errorf("network %s: see vmchamp self status", n)
		}
	}
	return nil
}
