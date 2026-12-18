package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// status (settingsLines) shows gpu like the other settings: native with
// its memory budget when set, off only in the full list (--verbose) and
// only for a vm.
func TestGPUStatusLine(t *testing.T) {
	line := func(s *settings.Settings, all bool) string {
		for _, l := range settingsLines(s, nil, all, netd.Network{}) {
			if l.key == "gpu" {
				return l.value
			}
		}
		return "<none>"
	}
	s := &settings.Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048, DiskGiB: 100, Network: engine.NetAll, GPU: engine.GPUNative, GPUMemMiB: 8192}
	if got := line(s, false); !strings.HasPrefix(got, "native") || !strings.Contains(got, "GPU memory up to 8 GiB") || strings.Contains(got, "quarter") {
		t.Errorf("native 8G: %q", got)
	}
	s.GPUMemMiB = 0
	if got := line(s, false); !strings.Contains(got, "a quarter of the host's") {
		t.Errorf("native default: %q", got)
	}
	s.GPU = ""
	if got := line(s, false); got != "<none>" {
		t.Errorf("off, short: %q", got)
	}
	if got := line(s, true); got != "off" {
		t.Errorf("off, all: %q", got)
	}
	c := &settings.Settings{Backend: engine.BackendContainer, Network: engine.NetAll}
	if got := line(c, true); got != "<none>" {
		t.Errorf("container: %q", got)
	}
	var b bytes.Buffer
	s.GPU = engine.GPUNative
	showSettings(&b, s, nil, false, netd.Network{})
	if !strings.Contains(b.String(), "gpu ") {
		t.Errorf("showSettings:\n%s", b.String())
	}
}
