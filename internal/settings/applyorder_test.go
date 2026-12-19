package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// The release notes' line works on a new project, in its order and any
// other: setup applies features last (ApplyOrder), after gpu and distro.
func TestApplyOrderDesktopGPU(t *testing.T) {
	ks := ApplyOrder()
	if ks[len(ks)-1] != "features" || len(ks) != len(SetupKeys()) || slices.Index(ks, "backend") > slices.Index(ks, "network") {
		t.Fatalf("order %v", ks)
	}
	h := Host{CPUs: 4, MemMiB: 8192, VMs: true, Features: []FeatureChoice{
		{Name: "desktop-gpu", Summary: "d", Requires: &guest.Requires{Kind: []string{"vm"}, Linux: []string{"cachyos"}, GPU: "without a GPU: feature desktop"}},
	}}
	apply := func(pairs []string) (Settings, error) {
		s := Settings{Backend: engine.BackendVM, Distro: "debian", CPUs: 2, MemMiB: 2048}
		pairs = slices.Clone(pairs)
		slices.SortStableFunc(pairs, func(a, b string) int {
			ka, _, _ := strings.Cut(a, "=")
			kb, _, _ := strings.Cut(b, "=")
			return slices.Index(ks, ka) - slices.Index(ks, kb)
		})
		for _, p := range pairs {
			k, v, _ := strings.Cut(p, "=")
			if err := s.Set(h, k, v); err != nil {
				return s, err
			}
		}
		return s, s.SaveMisfit(h)
	}
	line := []string{"gpu=native", "features=desktop-gpu", "distro=cachyos"}
	for _, p := range [][]string{line, {line[1], line[2], line[0]}, {line[2], line[1], line[0]}} {
		s, err := apply(p)
		if err != nil || s.Features != "desktop-gpu" || s.GPU != engine.GPUNative || s.Distro != "cachyos" {
			t.Errorf("%v: %v %+v", p, err, s)
		}
	}
	if _, err := apply([]string{"features=desktop-gpu", "distro=cachyos"}); err == nil || !strings.Contains(err.Error(), "needs gpu=native") {
		t.Errorf("without gpu: %v", err)
	}
}
