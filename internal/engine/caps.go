package engine

import "fmt"

// Caps are what a backend's machines are and have, for the code outside
// the backends: it asks these (Backend.Caps, CapsOf, Machine.Caps), not
// the backend's name. A new backend declares its own.
type Caps struct {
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
	// Console: a machine has a serial console log (logs --console, a
	// crash's tail in status).
	Console bool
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
}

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
		Noun:        "vm",
		Console:     true,
		OwnClock:    true,
		ClosedVia:   ClosedVsock,
		ClosedNeeds: vsockdName,
	}
	dockerCaps = Caps{
		Noun:      "container",
		Aside:     "the host's kernel",
		RevLabel:  ContainerRevLabel,
		Rev:       ContainerRev,
		ClosedVia: ClosedExec,
		NetdApart: true,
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
