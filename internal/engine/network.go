package engine

import (
	"context"
	"fmt"
	"maps"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// Network modes, recorded as SettingLabel("network").
const (
	NetAll      = "all"      // the internet, the LAN and the host's loopback
	NetInternet = "internet" // the internet, not the LAN or the host (netd's, also a container's)
	NetFiltered = "filtered" // what the project's network rules allow, filtered by netd (DNS, addresses, names)
	NetClosed   = "closed"   // no network at all
)

// DefaultNetwork is a new project's mode on every backend.
func DefaultNetwork(string) string { return NetInternet }

// IsolatedNetwork tells whether mode gives no network at all.
func IsolatedNetwork(mode string) bool { return mode == NetClosed }

// Isolated tells whether m has no network at all.
func (m *Machine) Isolated() bool { return IsolatedNetwork(m.Labels[SettingLabel("network")]) }

// Filtered tells whether m runs in network mode filtered.
func (m *Machine) Filtered() bool { return m.Labels[SettingLabel("network")] == NetFiltered }

// netdMode is netd's --mode for a network mode with a NIC.
func netdMode(mode string) string {
	switch mode {
	case NetAll, NetFiltered:
		return mode
	}
	return NetInternet
}

// LiveNetwork tells whether running m can switch to mode to at once (only
// netd's policy differs) and if not why; "" if m is stopped or already in to.
func LiveNetwork(m *Machine, to string) (bool, string) {
	from := m.Labels[SettingLabel("network")]
	if !m.Running() || from == to {
		return false, ""
	}
	// A container's netd runs apart from it; a vm's NIC is netd's.
	ctr := m.Caps().NetdApart
	switch {
	case !netdNetwork(to) && ctr:
		return false, "a container goes to network " + to + " only by a restart"
	case !netdNetwork(to):
		return false, "network " + to + " has no network card"
	case !netdNetwork(from) && ctr:
		return false, "a container leaves network " + from + " only by a restart"
	case !netdNetwork(from) || m.Vsock:
		return false, "the machine has no network card in network " + from
	case ctr && m.NetdDown:
		return false, "its network helper does not run"
	}
	return true, ""
}

// SwitchNetwork switches running m to mode to at once, in netd and in m's
// record (so a restart keeps it), and updates m.Labels. The guest's own
// record (vmchamp-info, the prompt) is the caller's to write.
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
		// Roll netd back so it agrees with the record.
		netd.Control(ctx, ctl, "mode "+from)
		return err
	}
	l := maps.Clone(m.Labels)
	l[SettingLabel("network")] = to
	m.Labels = l
	return nil
}

// NetworkState is the mode m's netd has in force: m's own (its record)
// or, until m stops, another (SwitchNetworkUntilStop); ok false if no
// netd answers.
func NetworkState(ctx context.Context, m *Machine) (mode string, ok bool) {
	if !m.Running() || !netdNetwork(m.Labels[SettingLabel("network")]) {
		return "", false
	}
	ctl, err := NetdControl(ctx, m)
	if err != nil || ctl == "" {
		return "", false
	}
	if _, err := os.Stat(ctl); err != nil {
		return "", false
	}
	mode, err = netd.QueryMode(ctx, ctl)
	return mode, err == nil
}

// SwitchNetworkUntilStop switches running m to mode to in netd only: m's
// record keeps its own mode, so its next start (and a netd that starts
// again) has that one. to may be m's own mode: that ends such a switch.
func SwitchNetworkUntilStop(ctx context.Context, m *Machine, to string) error {
	own := m.Labels[SettingLabel("network")]
	if to != own {
		if ok, why := LiveNetwork(m, to); !ok {
			if why == "" {
				why = "it does not run"
			}
			return fmt.Errorf("%s: network %s cannot be switched to at once: %s", m.Name, to, why)
		}
	}
	ctl, err := NetdControl(ctx, m)
	if err != nil {
		return err
	}
	if ctl == "" {
		return fmt.Errorf("%s has no netd", m.Name)
	}
	if _, err := netd.Control(ctx, ctl, "mode "+to); err != nil {
		return fmt.Errorf("%s: netd: %w", m.Name, err)
	}
	return nil
}

// netdBackend is a backend whose machines can be on netd's network.
type netdBackend interface {
	// netdControl is NetdControl of its machine m.
	netdControl(ctx context.Context, m *Machine) (string, error)
	// recordNetwork records mode as m's network for its next start.
	recordNetwork(ctx context.Context, m *Machine, mode string) error
}

// NetdControl is the path of m's netd control socket; "" if m has no netd.
func NetdControl(ctx context.Context, m *Machine) (string, error) {
	if b, ok := BackendOf(m).(netdBackend); ok {
		return b.netdControl(ctx, m)
	}
	return "", nil
}

// recordNetwork records mode as m's network for its next start.
func recordNetwork(ctx context.Context, m *Machine, mode string) error {
	if b, ok := BackendOf(m).(netdBackend); ok {
		return b.recordNetwork(ctx, m, mode)
	}
	return fmt.Errorf("%s: its network cannot be switched", m.Name)
}
