//go:build vmlive

package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestFeatureNix: feature nix on vm and docker (Debian, full mode):
// its layer builds with the pinned nixpkgs (devbox from that release,
// audit CUS-2), the first start puts Nix and devbox in the home's store,
// and nix shell nixpkgs#hello runs hello (internet: the flake registry
// and nixpkgs come from GitHub, hello from cache.nixos.org).
func TestFeatureNix(t *testing.T) {
	if !cfg.full {
		t.Skip("full mode only (a layer of its own, downloads)")
	}
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			t.Parallel()
			busy(t)
			m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "nix", network: "internet"})
			m.setSetting(t, "features", "nix")
			t0 := time.Now()
			out := m.start(t, buildTimeout)
			t.Logf("%s: start with features=nix %v", b, time.Since(t0).Round(time.Second))
			installedOrCached(t, m, out, "nix")
			// An interactive bash, as the user's: vmchamp's bashrc snippet puts
			// Nix's profile and devbox's on the PATH.
			got, err := m.ssh(t, sshTimeout, "bash -ic 'nix --version && devbox version && readlink -f \"$(command -v devbox)\"'")
			if err != nil || !hasWords(got, "nix", "2.36.0") || !strings.Contains(got, "/nix/store/") {
				t.Errorf("nix and devbox after the first start: %v\n%s", err, indent(tail(got, 30)))
			}
			got, err = m.ssh(t, 15*time.Minute, "bash -ic 'nix shell nixpkgs#hello -c hello' 2>&1")
			if err != nil || !strings.Contains(got, "Hello, world!") {
				t.Errorf("nix shell nixpkgs#hello -c hello: %v\n%s", err, indent(tail(got, 30)))
			}
		})
	}
}
