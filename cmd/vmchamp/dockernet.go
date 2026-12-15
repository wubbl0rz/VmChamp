package main

import (
	"context"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"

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
// hide: lan (the host's) and m's own, as far as they are in guest.NetPools
// (the part of each that is): the host decides, the machine learns
// nothing of the host's other networks (LAN, VPN) from its argv.
func netPoolsTaken(m *engine.Machine, lan []netip.Prefix) []netip.Prefix {
	all := slices.Clone(lan)
	if m != nil && m.Net.Valid() {
		all = append(all, m.Net.Subnet)
	}
	var taken []netip.Prefix
	for _, t := range all {
		t = t.Masked()
		for _, p := range guest.NetPools {
			if !t.Overlaps(p) {
				continue
			}
			in := p // t holds all of p
			if t.Bits() > p.Bits() {
				in = t
			}
			if !slices.Contains(taken, in) {
				taken = append(taken, in)
			}
		}
	}
	return taken
}

// netPoolsWait is how long netpools may take in the machine; its output
// is capped at netPoolsMax (the machine could write without end).
var netPoolsWait, netPoolsMax = 2 * time.Minute, 16 << 10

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
	out := engine.HeadBuffer{Max: netPoolsMax}
	argv := netPoolsArgv(netPoolsTaken(m, lan), booted)
	ectx, cancel := context.WithTimeout(ctx, netPoolsWait)
	defer cancel()
	said := engine.HeadBuffer{Max: 4 << 10}
	if err := engine.BackendOf(m).Exec(ectx, io.Discard, m.Name, engine.ExecOptions{Command: argv, Stdout: &out, Stderr: io.MultiWriter(t.Log(), &said)}); err != nil {
		err = helperError(ctx, p, err, said.String()) // a kept machine of an older vmchamp
		t.Warn("Docker's and Podman's networks in the machine: %s", ui.Clean(ui.Cut(err.Error(), 300)))
		return
	}
	netPoolsReport(t, out.String(), hereOpt(p))
}

// netPoolsReport shows guest.NetPoolsApply's lines: the machine's words
// (its root can print anything there), each made one plain line.
func netPoolsReport(t *ui.Task, out, opt string) {
	for _, l := range strings.Split(out, "\n") {
		text := func(prefix string) string { return ui.Clean(ui.Cut(strings.TrimPrefix(l, prefix), 400)) }
		switch {
		case strings.HasPrefix(l, guest.NetPoolsWarn):
			t.Warn("%s", text(guest.NetPoolsWarn))
		case strings.HasPrefix(l, guest.NetPoolsRestart):
			t.Warn("%s (%s)", text(guest.NetPoolsRestart), restartCmd(opt))
		case strings.HasPrefix(l, guest.NetPoolsNote):
			t.Hint("%s", text(guest.NetPoolsNote))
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

const netPoolsHint = "set bip and default-address-pools in " + guest.DockerConfig + " of the machine (Podman: default_subnet_pools)"
