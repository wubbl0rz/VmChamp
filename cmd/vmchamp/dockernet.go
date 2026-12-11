package main

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// netPoolFeatures tells whether features have networks of their own in the
// machine (guest.NetPools).
func netPoolFeatures(features []string) bool {
	return slices.Contains(features, "docker") || slices.Contains(features, "podman")
}

// netPoolsTaken are the networks Docker's and Podman's in m must not
// hide: lan (the host's) and m's own.
func netPoolsTaken(m *engine.Machine, lan []netip.Prefix) []netip.Prefix {
	taken := slices.Clone(lan)
	if m != nil && m.Net.Valid() {
		taken = append(taken, m.Net.Subnet)
	}
	return taken
}

// netPoolsArgv runs guest.NetPoolsApply in the machine.
func netPoolsArgv(taken []netip.Prefix, booted bool) []string {
	argv := []string{plan.GuestBin, "internal", "guest", "netpools"}
	if booted {
		argv = append(argv, "--boot")
	}
	for _, p := range taken {
		argv = append(argv, p.String())
	}
	return argv
}

// applyNetPools gives Docker's and Podman's networks in m a pool free of
// the host's networks (guest.NetPoolsApply) and tells what it says.
// booted: this start booted m, so dockerd may restart.
func applyNetPools(ctx context.Context, t *ui.Task, p *project.Project, features []string, m *engine.Machine, lan []netip.Prefix, booted bool) {
	if !netPoolFeatures(features) {
		return
	}
	var out bytes.Buffer
	argv := netPoolsArgv(netPoolsTaken(m, lan), booted)
	if err := engine.BackendOf(m).Exec(ctx, io.Discard, m.Name, engine.ExecOptions{Command: argv, Stdout: &out, Stderr: t.Log()}); err != nil {
		t.Warn("Docker's and Podman's networks in the machine: %v", err)
		return
	}
	netPoolsReport(t, out.String(), hereOpt(p))
}

// netPoolsReport shows guest.NetPoolsApply's lines.
func netPoolsReport(t *ui.Task, out, opt string) {
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, guest.NetPoolsWarn):
			t.Warn("%s", strings.TrimPrefix(l, guest.NetPoolsWarn))
		case strings.HasPrefix(l, guest.NetPoolsRestart):
			t.Warn("%s (%s)", strings.TrimPrefix(l, guest.NetPoolsRestart), restartCmd(opt))
		case strings.HasPrefix(l, guest.NetPoolsNote):
			t.Hint("%s", strings.TrimPrefix(l, guest.NetPoolsNote))
		}
	}
}

// netPoolsDetail says, for vmchamp status, that lan leaves Docker and
// Podman no free pool; "" if it does.
func netPoolsDetail(features []string, lan []netip.Prefix) string {
	if !netPoolFeatures(features) || guest.NetPoolsFree(lan) {
		return ""
	}
	ps := guest.NetPools
	return "the host has networks in all of " + ps[0].Addr().String() + "-" + ps[len(ps)-1].String() +
		", Docker's and Podman's pools in the machine: the machine reaches some of the host's addresses in Docker or Podman, not on the host's network"
}

const netPoolsHint = "set bip and default-address-pools in the machine's " + guest.DockerConfig + " (Podman: default_subnet_pools)"
