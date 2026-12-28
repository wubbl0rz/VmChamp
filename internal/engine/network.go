package engine

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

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
	case m.NetdDown:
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
	clearNetdMode(filepath.Dir(ctl))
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
// record keeps its own mode, so its next start has that one. A netd that is
// started again keeps to: a crash must not open what was closed. to may be m's own mode: that ends such a switch.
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
	run := filepath.Dir(ctl)
	if to == own {
		clearNetdMode(run)
		return nil
	}
	if err := os.WriteFile(filepath.Join(run, netdModeFile), []byte(to+"\n"), 0o600); err != nil {
		return fmt.Errorf("%s: network %s is on, but a restart of its network helper would end it: %w", m.Name, to, err)
	}
	return nil
}

// netdModeFile, in a machine's runtime dir, is the mode netd was switched to
// until the machine stops.
const netdModeFile = "netd.mode"

// clearNetdMode ends the switch until stop recorded in run.
func clearNetdMode(run string) { os.Remove(filepath.Join(run, netdModeFile)) }

// netdModeNow is the mode a netd started again gets: the one it was switched
// to until the machine stops, else own.
func netdModeNow(run, own string) string {
	b, err := os.ReadFile(filepath.Join(run, netdModeFile))
	if mode := strings.TrimSpace(string(b)); err == nil && netdNetwork(mode) {
		return mode
	}
	return own
}

// RestartNetd starts the netd of the running machine m again. The caller
// holds the machine lock, so no stop runs meanwhile.
func RestartNetd(ctx context.Context, m *Machine) error {
	if b, ok := BackendOf(m).(netdBackend); ok {
		return b.restartNetd(ctx, m)
	}
	return fmt.Errorf("%s has no netd", m.Name)
}

// NetdEnd is what m's netd said as it ended, one line; "" if nothing (it
// was killed).
func NetdEnd(ctx context.Context, m *Machine) string {
	ctl, err := NetdControl(ctx, m)
	if err != nil || ctl == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(ctl), "netd.err"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	last := lines[len(lines)-1]
	return strings.ToValidUTF8(last[:min(len(last), 300)], "")
}

// netdDownFix is what to run for m, whose netd is gone.
func netdDownFix(m *Machine) string {
	if m.NetdLost {
		return "vmchamp stop, then start, gives it a new one"
	}
	return "vmchamp start starts it again"
}

// netdBackend is a backend whose machines can be on netd's network.
type netdBackend interface {
	// netdControl is NetdControl of its machine m.
	netdControl(ctx context.Context, m *Machine) (string, error)
	// recordNetwork records mode as m's network for its next start.
	recordNetwork(ctx context.Context, m *Machine, mode string) error
	// restartNetd is RestartNetd of its machine m.
	restartNetd(ctx context.Context, m *Machine) error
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
