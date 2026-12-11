package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// status's devices line: a line per device, its state as an aside (it
// was one line of "Title (state) · Title (state (…))", long and nested).
func TestDevicesLine(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	p := project.At(t.TempDir())
	s := &settings.Settings{Devices: "0fcf:1009,1050:0407"}
	sts := []deviceState{
		{Spec: "0fcf:1009", Title: "ANT Stick", State: "attached"},
		{Spec: "1050:0407", Title: "Ledger Nano", State: "not attached: no access"},
	}
	b, _ := json.Marshal(sts)
	file, err := p.DevicesFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := devicesLine(p, s, true), "ANT Stick · attached\nLedger Nano · not attached: no access"; got != want {
		t.Errorf("running:\n%q\nwant\n%q", got, want)
	}
	if got := devicesLine(p, s, false); strings.Count(got, "\n") != 1 || strings.Contains(got, "attached") {
		t.Errorf("stopped: %q", got)
	}
}
