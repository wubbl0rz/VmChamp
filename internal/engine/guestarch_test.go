package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// Every architecture vmchamp runs machines on has a pinned builder kernel of
// its own and a console, its disk and network in both module lists, and a way
// for a panic to end the vm.
func TestGuestArches(t *testing.T) {
	for _, arch := range plan.Arches {
		pin, g := builderKernels[arch], guestArches[arch]
		if !strings.HasPrefix(pin.URL, "https://snapshot.debian.org/") || !strings.HasSuffix(pin.URL, "_"+arch+".deb") || len(pin.SHA256) != 64 {
			t.Errorf("%s: kernel pin %+v", arch, pin)
		}
		if !strings.HasPrefix(g.cmdline, "console=tty") {
			t.Errorf("%s: cmdline %q", arch, g.cmdline)
		}
		for _, m := range []string{"virtio_blk", "virtio_net", "ext4"} {
			if !slices.Contains(g.bootstrapModules, m) || !slices.Contains(g.builderInitrd, m) {
				t.Errorf("%s: no %s", arch, m)
			}
		}
		if !slices.Contains(g.bootstrapModules, "pvpanic_pci") && !strings.Contains(g.cmdline, "panic=") {
			t.Errorf("%s: a panic hangs the vm", arch)
		}
	}
}
