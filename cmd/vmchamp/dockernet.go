package main

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// dockerNetOverlap are the host's networks (lan: netd.HostNetworks) that
// the feature docker's networks in the machine (guest.DockerNet)
// overlap, none without docker in features.
func dockerNetOverlap(features []string, lan []netip.Prefix) []netip.Prefix {
	if !slices.Contains(features, "docker") {
		return nil
	}
	dn := netip.MustParsePrefix(guest.DockerNet)
	var hit []netip.Prefix
	for _, p := range lan {
		if p.Overlaps(dn) {
			hit = append(hit, p)
		}
	}
	return hit
}

// dockerNetDetail says what the overlap of hit means; dockerNetHint what
// to do about it.
func dockerNetDetail(hit []netip.Prefix) string {
	var ns []string
	for _, p := range hit {
		ns = append(ns, p.String())
	}
	return "Docker's networks in the machine (" + guest.DockerNet + ") overlap the host's " + strings.Join(ns, ", ") +
		": the machine reaches those addresses in Docker, not on the host's network"
}

const dockerNetHint = "change bip and default-address-pools in the machine's /etc/docker/daemon.json, then sudo systemctl restart docker"
