package engine

import (
	"fmt"
	"slices"
)

// Caps are what a backend's machines are and have, for the code outside
// the backends: it asks these (Backend.Caps, CapsOf, Machine.Caps), not
// the backend's name. A new backend declares its own.
type Caps struct {
	// Kind is what a machine is: a VM (its own kernel; the host runs
	// those only where it can: CanQEMU) or a container (the host's).
	Kind Kind
	// Sizes are the size settings a machine takes (SizeCPUs, ...), each
	// of which Resize changes on the stopped machine (a disk only
	// grows); none: it takes what the host has. SizeNested is nested
	// virtualization: /dev/kvm in the machine.
	Sizes SizeSet
	// Noun is what a machine of the backend is called in what vmchamp
	// says: "vm", "container".
	Noun string
	// Aside is said beside Noun where it matters what the machine runs
	// on: "the host's kernel"; "" for nothing to say.
	Aside string
	// RevLabel and Rev: the label a machine of the backend records the
	// backend's own revision in, and this vmchamp's (a machine of
	// another is made anew, one of a newer refused); "" for none.
	RevLabel, Rev string
	// Console: a machine has a serial console log, a file of the host
	// (logs --console, a crash's tail in status).
	Console bool
	// Output: a machine's own output (its init's) is kept by
	// its engine, read through the engine's API (Output): logs --console
	// shows it, as `docker logs` does.
	Output bool
	// OwnClock: a machine keeps its own clock, which the bridge sets to
	// the host's (else it has the host's).
	OwnClock bool
	// ClosedVia is how vmchamp reaches a machine of network closed.
	ClosedVia ClosedVia
	// ClosedNeeds is the host's tool network closed needs (HasVsock
	// says whether the host has it), "" for none.
	ClosedNeeds string
	// NetdApart: a machine's netd runs apart from it: it can be down
	// while the machine runs (Machine.NetdDown), and is started again.
	NetdApart bool
	// Artifact is what a machine is made of, and its base and features'
	// layer are.
	Artifact Artifact
	// HostDisk: a machine's root disk is a file of the host, in
	// vmchamp's cache: what it takes shows (ls, status), and the cache's
	// free space counts.
	HostDisk bool
	// HostGuestBin: the guest binary a machine runs is the host's,
	// shared into it at boot (MachinePaths.GuestBin).
	HostGuestBin bool
	// HostEngine: a machine is a container of a container engine
	// (the host's, or one its settings record): it runs only with one,
	// that engine's errors are its own, and an engine may hold another
	// setup's machines (OwnMachine).
	HostEngine bool
}

// Artifact is what a backend's machines are made of.
type Artifact uint8

const (
	// ArtifactImage: an image of the machine's engine.
	ArtifactImage Artifact = iota + 1
	// ArtifactDisk: a disk the builder makes of the image (a base disk,
	// a features' layer on it), which the machine's own disk is a
	// layer on.
	ArtifactDisk
)

// EngineCaps are what the host's container engine (this run's) is, as
// far as it answered (EngineCapsOf): none is taken as rootful Docker.
type EngineCaps struct {
	Podman, Rootless bool
}

// RootlessPodman: the engine is rootless Podman.
func (e EngineCaps) RootlessPodman() bool { return e.Podman && e.Rootless }

// Kind is what a backend's machines are.
type Kind uint8

const (
	KindVM Kind = iota + 1
	KindContainer
)

// String is the kind's name, what a feature's requires name (guest's
// KindVM, KindContainer) and InfoFile records: "vm", "container"; ""
// for none.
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

// Has tells whether key is one of z.
func (z SizeSet) Has(key string) bool { return slices.Contains(z, key) }

// ClosedVia is how a machine without any network (NetClosed) is reached.
type ClosedVia uint8

const (
	// ClosedVsock: its vsock device (ClosedNeeds' tool on the host).
	ClosedVsock ClosedVia = iota + 1
	// ClosedExec: a command exec'd in it by its engine, whose network
	// of it is "none".
	ClosedExec
)

// The caps of vm and docker.
var (
	vmCaps = Caps{
		Kind:         KindVM,
		Sizes:        SizeSet{SizeCPUs, SizeMemory, SizeDisk, SizeNested, SizeBalloon},
		Noun:         "vm",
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
		Aside:      "the host's kernel",
		RevLabel:   ContainerRevLabel,
		Rev:        ContainerRev,
		ClosedVia:  ClosedExec,
		NetdApart:  true,
		Output:     true,
		Artifact:   ArtifactImage,
		HostEngine: true,
	}
)

func (VMBackend) Caps() Caps     { return vmCaps }
func (DockerBackend) Caps() Caps { return dockerCaps }

// CapsOf are the caps of the backend called name (Backends); none of an
// unknown one.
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

// Caps are the caps of m's backend.
func (m *Machine) Caps() Caps { return CapsOf(m.Backend) }

// Networks are the modes a machine of the backend gets, from open to
// closed, in the same order on every backend; tool: the host has
// ClosedNeeds' tool (HasVsock), without which there is no NetClosed.
func (c Caps) Networks(tool bool) []string {
	if c.ClosedNeeds != "" && !tool {
		return []string{NetAll, NetInternet, NetFiltered}
	}
	return []string{NetAll, NetInternet, NetFiltered, NetClosed}
}

// ClosedNeeds says what network closed lacks on backend, tool telling
// whether the host has ClosedNeeds' tool (HasVsock): "closed needs
// vhost-device-vsock"; "" if closed runs. The one text setup, check
// and start say it with.
func ClosedNeeds(backend string, tool bool) string {
	if c := CapsOf(backend); c.ClosedNeeds != "" && !tool {
		return NetClosed + " needs " + c.ClosedNeeds
	}
	return ""
}

// NetworkOK tells whether a machine of backend runs in network mode
// here: closed only with what it needs (ClosedNeeds, HasVsock).
func NetworkOK(backend, network string) error {
	if IsolatedNetwork(network) {
		if n := ClosedNeeds(backend, HasVsock()); n != "" {
			return fmt.Errorf("network %s: see vmchamp self status", n)
		}
	}
	return nil
}
