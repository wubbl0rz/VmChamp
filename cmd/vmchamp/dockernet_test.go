package main

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// The machine's pools avoid the host's networks and its own; the guest tool
// gets them all, and --boot only when this start booted it.
func TestNetPoolsArgv(t *testing.T) {
	p := netip.MustParsePrefix
	m := &engine.Machine{Net: netd.Network{Subnet: p("10.0.3.0/24")}}
	taken := netPoolsTaken(m, []netip.Prefix{p("10.123.0.0/24")})
	got := netPoolsArgv(taken, true)
	want := []string{"/.vmchamp/vmchamp", "internal", "guest", "netpools", "--boot", "10.123.0.0/24", "10.0.3.0/24"}
	if !slices.Equal(got, want) {
		t.Errorf("argv %q, want %q", got, want)
	}
	if got := netPoolsArgv(netPoolsTaken(&engine.Machine{}, nil), false); slices.Contains(got, "--boot") || len(got) != 4 {
		t.Errorf("argv %q", got)
	}
}

// vmchamp status warns only when the host leaves no pool, and only with
// docker or podman.
func TestNetPoolsDetail(t *testing.T) {
	p := netip.MustParsePrefix
	if d := netPoolsDetail([]string{"docker"}, []netip.Prefix{p("10.123.7.0/24"), p("172.17.0.0/16")}); d != "" {
		t.Errorf("a free pool: %q", d)
	}
	vpn := []netip.Prefix{p("10.0.0.0/8")}
	if d := netPoolsDetail([]string{"build", "mise"}, vpn); d != "" {
		t.Errorf("without docker: %q", d)
	}
	for _, f := range []string{"docker", "podman"} {
		if d := netPoolsDetail([]string{f}, vpn); !strings.Contains(d, "10.123.0.0-10.127.0.0/16") {
			t.Errorf("%s: %q", f, d)
		}
	}
}
