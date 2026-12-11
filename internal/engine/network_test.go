package engine

import (
	"strings"
	"testing"
)

// TestLiveNetwork: only between internet, all and filtered, on netd's
// network, while it runs.
func TestLiveNetwork(t *testing.T) {
	vm := func(network, state string) *Machine {
		return &Machine{Name: "p", Backend: BackendVM, State: state, Vsock: network == NetClosed,
			Labels: map[string]string{SettingLabel("network"): network}}
	}
	ctr := func(network string) *Machine {
		return &Machine{Name: "vmchamp-p", Backend: BackendContainer, State: "running",
			Labels: map[string]string{SettingLabel("network"): network}}
	}
	down := ctr(NetAll)
	down.NetdDown = true
	for _, tc := range []struct {
		m    *Machine
		to   string
		want bool
		why  string // in the reason; "": none
	}{
		{vm(NetFiltered, "running"), NetInternet, true, ""},
		{vm(NetInternet, "running"), NetAll, true, ""},
		{vm(NetAll, "running"), NetFiltered, true, ""},
		{vm(NetAll, "stopped"), NetFiltered, false, ""}, // the next start: Resize
		{vm(NetAll, "running"), NetAll, false, ""},      // nothing to do
		{vm(NetFiltered, "running"), NetClosed, false, "network closed has no network card"},
		{vm(NetClosed, "running"), NetInternet, false, "no network card in network closed"},
		{ctr(NetInternet), NetFiltered, true, ""},
		{ctr(NetFiltered), NetAll, true, ""},
		{ctr(NetAll), NetClosed, false, "a container goes to network closed only by a restart"},
		{ctr(NetClosed), NetAll, false, "a container leaves network closed only by a restart"},
		{down, NetInternet, false, "network helper does not run"},
	} {
		ok, why := LiveNetwork(tc.m, tc.to)
		if ok != tc.want || (tc.why == "") != (why == "") || !strings.Contains(why, tc.why) {
			t.Errorf("%s %s %v → %s: %v %q", tc.m.Backend, tc.m.State, tc.m.Labels, tc.to, ok, why)
		}
	}
}
