package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
)

// The header of self status names an installed but stopped engine after
// the engine it uses, as setup does: "podman not running".
func TestSelfBriefStopped(t *testing.T) {
	secs := []check.Section{{Title: "engine", Items: []check.Item{
		{Status: check.OK, Label: "container engine", Brief: "docker 29.1.0"},
		{Status: check.Info, Label: "podman", Detail: "not running", Brief: "not running"},
	}}}
	if got := strings.Join(selfBrief(secs), " · "); got != "docker 29.1.0 · podman not running" {
		t.Errorf("brief: %q", got)
	}
}
