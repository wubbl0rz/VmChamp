package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

func TestUsageText(t *testing.T) {
	u := engine.Usage{CPUPercent: 33.6, UsedBytes: 2150 << 20}
	m := &engine.Machine{Labels: map[string]string{engine.SettingLabel("memory"): "4096"}}
	if got := cpuText(u); got != "34%" {
		t.Errorf("cpu %q", got)
	}
	if got := memText(m, u, " / "); got != "2.1 GiB / 4.0 GiB" {
		t.Errorf("mem %q", got)
	}
	// A container's limit now (followHost changed it) before the label.
	if got := memText(m, engine.Usage{UsedBytes: 2150 << 20, LimitBytes: 30 << 30}, " / "); got != "2.1 GiB / 30.0 GiB" {
		t.Errorf("mem with the limit now %q", got)
	}
	// Without the label (an older machine): only what it uses.
	if got := memText(&engine.Machine{}, u, " / "); got != "2.1 GiB" {
		t.Errorf("mem without label %q", got)
	}
	// Under 1 MiB: in KiB, not "0 B".
	if got := memText(&engine.Machine{}, engine.Usage{UsedBytes: 552960}, " / "); got != "540 KiB" {
		t.Errorf("small mem %q", got)
	}
}
