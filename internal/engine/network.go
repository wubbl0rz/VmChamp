package engine

import (
	"context"
	"fmt"
	"maps"
	"os"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// The network modes of a machine (settings' network), recorded as its
// SettingLabel("network").
const (
	NetAll      = "all"      // the internet, the LAN and the host's loopback
	NetInternet = "internet" // the internet, not the LAN or the host (netd's, also a container's)
	NetFiltered = "filtered" // what the project's network rules allow, filtered by netd (DNS, addresses, names)
	NetClosed   = "closed"   // no network at all
)

// Networks are the modes backend offers, its default first: a
// container's is NetAll, a vm's NetInternet. A vm without a NIC
// (NetClosed) is reached over vsock: without vhost-device-vsock (vsock
// false, HasVsock) no NetClosed. Only vm looks at vsock.
func Networks(backend string, vsock bool) []string {
	switch {
	case backend == BackendDocker:
		return []string{NetAll, NetInternet, NetFiltered, NetClosed}
	case backend == BackendVM && !vsock:
		return []string{NetInternet, NetAll, NetFiltered}
	}
	return []string{NetInternet, NetAll, NetFiltered, NetClosed}
}

// DefaultNetwork is backend's default mode.
func DefaultNetwork(backend string) string { return Networks(backend, false)[0] }

// IsolatedNetwork tells whether mode gives the machine no network at
// all: NetClosed. (NetFiltered has netd's, which lets through the
// network rules allow.)
func IsolatedNetwork(mode string) bool { return mode == NetClosed }

// Isolated tells whether m has no network at all: network mode closed.
func (m *Machine) Isolated() bool { return IsolatedNetwork(m.Labels[SettingLabel("network")]) }

// Filtered tells whether m runs in network mode filtered: netd lets it
// reach only what its network rules allow.
func (m *Machine) Filtered() bool { return m.Labels[SettingLabel("network")] == NetFiltered }

// netdMode is netd's --mode of network mode (one with a NIC).
func netdMode(mode string) string {
	switch mode {
	case NetAll, NetFiltered:
		return mode
	}
	return NetInternet
}

// LiveNetwork tells whether the running machine m changes to network
// mode to at once (SwitchNetwork): between internet, all and filtered,
// on netd's network (a vm, a container whose netd runs), only netd's
// policy differs. If not, why not, ""
// for a machine that does not run (its next start applies it, as any
// change) or that has the mode already.
func LiveNetwork(m *Machine, to string) (bool, string) {
	from := m.Labels[SettingLabel("network")]
	if !m.Running() || from == to {
		return false, ""
	}
	ctr := m.Backend == BackendDocker
	switch {
	case !netdNetwork(to) && ctr:
		return false, "network " + to + " has no netd"
	case !netdNetwork(to):
		return false, "network " + to + " has no network card"
	case !netdNetwork(from) && ctr:
		return false, "the container has no netd in network " + from
	case !netdNetwork(from) || m.Vsock:
		return false, "the machine has no network card in network " + from
	case ctr && m.NetdDown:
		return false, "its netd does not run"
	}
	return true, ""
}

// SwitchNetwork changes the network mode of the running machine m to to
// at once (LiveNetwork says whether it can): its netd's policy (netd's
// control socket, "mode"), and what the machine is recorded with, so
// that its next start and a netd started again keep it. m's labels say
// the new mode then. What the machine itself says of its mode (Setup's
// record: vmchamp-info, the prompt) is the caller's to write.
func SwitchNetwork(ctx context.Context, m *Machine, to string) error {
	if ok, why := LiveNetwork(m, to); !ok {
		if why == "" {
			why = "it does not run or has the mode already"
		}
		return fmt.Errorf("%s: network %s cannot be switched to at once: %s", m.Name, to, why)
	}
	ctl, err := NetdControl(ctx, m)
	if err != nil {
		return err
	}
	if ctl == "" {
		return fmt.Errorf("%s has no netd", m.Name)
	}
	from := m.Labels[SettingLabel("network")]
	if _, err := netd.Control(ctx, ctl, "mode "+to); err != nil {
		return fmt.Errorf("%s: netd: %w", m.Name, err)
	}
	if err := recordNetwork(ctx, m, to); err != nil {
		// As it was: netd and the record agree.
		netd.Control(ctx, ctl, "mode "+from)
		return err
	}
	l := maps.Clone(m.Labels)
	l[SettingLabel("network")] = to
	m.Labels = l
	return nil
}

// NetworkState is what the netd of the running machine m has in force
// now (netd.ModeState): during a timed switch (SwitchNetworkUntil) its
// mode, end and the mode after; else m's mode. ok false: m has no netd
// that answers (not running, closed, a vm on vsock, a container's netd
// down).
func NetworkState(ctx context.Context, m *Machine) (st netd.ModeState, ok bool) {
	if !m.Running() || !netdNetwork(m.Labels[SettingLabel("network")]) {
		return netd.ModeState{}, false
	}
	ctl, err := NetdControl(ctx, m)
	if err != nil || ctl == "" {
		return netd.ModeState{}, false
	}
	if _, err := os.Stat(ctl); err != nil {
		return netd.ModeState{}, false
	}
	st, err = netd.QueryMode(ctx, ctl)
	return st, err == nil
}

// SwitchNetworkUntil changes the network mode of the running machine m
// to to until until, when its netd goes back to m's own mode by itself
// (netd's control socket, "mode NAME until T then AFTER"): what m is
// recorded with stays, so that a stop or a new start ends it. A switch
// LiveNetwork refuses is refused; also one to m's own mode.
func SwitchNetworkUntil(ctx context.Context, m *Machine, to string, until time.Time) error {
	own := m.Labels[SettingLabel("network")]
	if to == own {
		return fmt.Errorf("%s: network %s is its own mode", m.Name, to)
	}
	if ok, why := LiveNetwork(m, to); !ok {
		if why == "" {
			why = "it does not run"
		}
		return fmt.Errorf("%s: network %s cannot be switched to at once: %s", m.Name, to, why)
	}
	ctl, err := NetdControl(ctx, m)
	if err != nil {
		return err
	}
	if ctl == "" {
		return fmt.Errorf("%s has no netd", m.Name)
	}
	st := netd.ModeState{Mode: to, Until: until, After: own}
	if _, err := netd.Control(ctx, ctl, "mode "+st.String()); err != nil {
		return fmt.Errorf("%s: netd: %w", m.Name, err)
	}
	return nil
}

// EndTimedNetwork ends the timed switch of the running machine m
// (SwitchNetworkUntil) at once: its netd goes back to m's own mode.
func EndTimedNetwork(ctx context.Context, m *Machine) error {
	ctl, err := NetdControl(ctx, m)
	if err != nil {
		return err
	}
	if ctl == "" {
		return fmt.Errorf("%s has no netd", m.Name)
	}
	if _, err := netd.Control(ctx, ctl, "mode "+m.Labels[SettingLabel("network")]); err != nil {
		return fmt.Errorf("%s: netd: %w", m.Name, err)
	}
	return nil
}

// recordNetwork records mode as the network of m: a vm's state (its
// next boot's), a container's file of the host (setNetwork).
func recordNetwork(ctx context.Context, m *Machine, mode string) error {
	if m.Backend == BackendDocker {
		cli, err := dockerClient(ctx)
		if err != nil {
			return err
		}
		eng, err := EngineID(cli)
		if err != nil {
			return err
		}
		return setNetwork(eng, m.Name, mode)
	}
	_, s, err := vmMachine(ctx, m.Name)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("vm %s: there is no such machine", m.Name)
	}
	dir, err := vmDir(m.Name)
	if err != nil {
		return err
	}
	s.Network = mode
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	s.Labels[SettingLabel("network")] = mode
	return s.save(dir)
}
