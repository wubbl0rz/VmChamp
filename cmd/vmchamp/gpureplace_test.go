package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// The setting gpu needs no new machine: a stopped vm takes it (on or
// off) at its next start.
func TestGPUResizes(t *testing.T) {
	s := &settings.Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048, DiskGiB: 100, Balloon: true}
	labels := func(gpu string) map[string]string {
		l := map[string]string{plan.HashLabel: "h"}
		for k, v := range s.VM() {
			l[engine.SettingLabel(k)] = v
		}
		if gpu != "" {
			l[engine.SettingLabel("gpu")] = gpu
		}
		return l
	}
	m := &engine.Machine{Backend: engine.BackendVM, Labels: labels("")}
	s.GPU = engine.GPUNative
	why, rs := replaceReasons(m, s, "", "h", "")
	if len(why) > 0 || rs.GPU == nil || *rs.GPU != engine.GPUNative || rs.String() != "gpu off → native" {
		t.Fatalf("on: %v %+v %q", why, rs, rs.String())
	}
	if rs.labels()[engine.SettingLabel("gpu")] != engine.GPUNative {
		t.Fatalf("labels %v", rs.labels())
	}
	s.GPU = ""
	m.Labels = labels(engine.GPUNative)
	why, rs = replaceReasons(m, s, "", "h", "")
	if len(why) > 0 || rs.GPU == nil || *rs.GPU != "" || rs.String() != "gpu native → off" {
		t.Fatalf("off: %v %+v %q", why, rs, rs.String())
	}
	m.Labels = labels("")
	if why, rs := replaceReasons(m, s, "", "h", ""); len(why) > 0 || rs.any() {
		t.Fatalf("none: %v %+v", why, rs)
	}
}
