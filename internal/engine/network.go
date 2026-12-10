package engine

import (
	"context"
	"fmt"
	"maps"
	"os"
	"time"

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

// NetworkState is the mode m's netd has in force, including a timed switch;
// ok false if no netd answers.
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

// SwitchNetworkUntil switches running m to mode to until until, when netd
// reverts by itself. m's record is unchanged, so a restart ends it too.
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

// EndTimedNetwork ends m's SwitchNetworkUntil at once.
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
