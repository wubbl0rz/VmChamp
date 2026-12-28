package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNetdModeNow: a netd started again keeps a switch until stop, and only
// a mode netd has.
func TestNetdModeNow(t *testing.T) {
	run := t.TempDir()
	if got := netdModeNow(run, NetInternet); got != NetInternet {
		t.Errorf("no switch: %q", got)
	}
	for _, tc := range [][2]string{{"filtered\n", NetFiltered}, {"all", NetAll}, {"closed\n", NetInternet}, {"", NetInternet}, {"x\n", NetInternet}} {
		if err := os.WriteFile(filepath.Join(run, netdModeFile), []byte(tc[0]), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := netdModeNow(run, NetInternet); got != tc[1] {
			t.Errorf("%q: %q, want %q", tc[0], got, tc[1])
		}
	}
	clearNetdMode(run)
	if got := netdModeNow(run, NetInternet); got != NetInternet {
		t.Errorf("cleared: %q", got)
	}
}

// TestNetdReturnsArgs: only a qemu started with reconnect-ms takes a new netd.
func TestNetdReturnsArgs(t *testing.T) {
	old := []string{"qemu", "-netdev", "stream,id=net0,server=off,addr.type=unix,addr.path=/r/net.sock",
		"-chardev", "socket,id=vsock,path=/r/v,reconnect-ms=1000"}
	if netReturnsArgs(old) || netReturnsArgs([]string{"qemu"}) || netReturnsArgs([]string{"-netdev"}) {
		t.Error("a qemu without it")
	}
	if !netReturnsArgs(qemuArgs(VMSpec{Name: "p", RuntimeDir: "/r", NetSocket: "/r/net.sock"}, "")) {
		t.Error("our own argv does not reconnect")
	}
}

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
	vmDown := vm(NetAll, "running")
	vmDown.NetdDown = true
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
		{vmDown, NetInternet, false, "network helper does not run"},
	} {
		ok, why := LiveNetwork(tc.m, tc.to)
		if ok != tc.want || (tc.why == "") != (why == "") || !strings.Contains(why, tc.why) {
			t.Errorf("%s %s %v → %s: %v %q", tc.m.Backend, tc.m.State, tc.m.Labels, tc.to, ok, why)
		}
	}
}
