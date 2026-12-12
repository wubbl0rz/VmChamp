package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// vmchamp unattended has its own help pages (otherwise hidden: TestHiddenCommands).
func TestUnattendedPages(t *testing.T) {
	for name, want := range map[string][]string{
		"unattended":        {"Usage: vmchamp unattended COMMAND", "  status ", "JSON"},
		"unattended status": {"Usage: vmchamp unattended status [-m NAME|DIR]", "JSON"},
	} {
		if _, ok := pages[name]; !ok {
			t.Fatalf("no help page for %s", name)
		}
		fl := newFlags(name)
		var b bytes.Buffer
		commandHelp(&b, name, fl)
		for _, w := range want {
			if !strings.Contains(b.String(), w) {
				t.Errorf("%s: no %q in:\n%s", name, w, b.String())
			}
		}
	}
}

// unattended status's JSON.
func TestStateOf(t *testing.T) {
	p := isolatedProject(t)
	st, err := stateOf(p, "/home/u", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "none" || st.Settings || st.Name != p.Name || st.Machine != p.VM() || st.Scratch {
		t.Errorf("no machine: %+v", st)
	}
	if !slices.Equal(st.SSH.Aliases, []string{p.Name + "." + thisSetup().ID + ".vmchamp", "open." + p.Name + "." + thisSetup().ID + ".vmchamp"}) || st.SSH.Config != sshConfigPath("/home/u", p.Name) || !strings.HasPrefix(st.SSH.Config, "/home/u/.ssh/vmchamp/") {
		t.Errorf("ssh: %+v", st.SSH)
	}
	if st.Paths["settings"] == "" || st.Paths["home"] == "" || st.Paths["bridge_log"] == "" {
		t.Errorf("paths: %v", st.Paths)
	}
	if st.AsksOpen != 0 {
		t.Errorf("asks_open %d without asks", st.AsksOpen)
	}
	apath, _ := p.AskFile()
	for _, r := range []string{"allow name/https pypi.org:443", "allow name/https crates.io:443"} {
		if err := asks.Update(apath, func(f *asks.File) error { _, _, err := f.Add(r, r, "why", time.Now()); return err }); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := stateOf(p, "/home/u", nil, nil); st.AsksOpen != 2 {
		t.Errorf("asks_open %d, want 2", st.AsksOpen)
	}
	s := &settings.Settings{Backend: engine.BackendContainer, Network: engine.NetAll}
	m := &engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendContainer,
		Labels:       map[string]string{engine.SettingLabel("network"): engine.NetInternet},
		PortMappings: []engine.PortMapping{{Guest: 22, Host: 40022, Protocol: "tcp"}}}
	st, err = stateOf(p, "/home/u", s, m)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "stopped" || !st.Settings || st.Backend != engine.BackendContainer || st.Network != engine.NetInternet || st.SSH.Port != 40022 {
		t.Errorf("stopped machine: %+v", st)
	}
	if len(st.Outdated) == 0 {
		t.Errorf("a machine without labels is not outdated: %+v", st)
	}
	m.State = "running"
	if st, _ = stateOf(p, "/home/u", s, m); st.State != "running" {
		t.Errorf("running: %q", st.State)
	}
	// Lists are never null.
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "null") {
		t.Errorf("JSON with null: %s", b)
	}
	if strings.Contains(string(b), "made_by_newer") {
		t.Errorf("made_by_newer of a machine of an older vmchamp: %s", b)
	}
	// Made by a newer vmchamp: reported as the downgrade guard does, not as
	// outdated or resized.
	m.Labels[machineRevLabel] = strconv.Itoa(plan.MachineRev + 1)
	m.Labels[builtByLabel] = "9.0.0"
	st, _ = stateOf(p, "/home/u", s, m)
	b, _ = json.Marshal(st)
	var back struct {
		Outdated    []string       `json:"outdated"`
		MadeByNewer map[string]any `json:"made_by_newer"`
	}
	json.Unmarshal(b, &back)
	if n := back.MadeByNewer; n == nil || n["by"] != "9.0.0" || n["kind"] != "machine" || n["rev"] != float64(plan.MachineRev+1) ||
		n["this_rev"] != float64(plan.MachineRev) || n["fix"] != "install vmchamp 9.0.0 or newer (vmchamp self upgrade)" || len(back.Outdated) != 0 {
		t.Errorf("made by a newer vmchamp: %s", b)
	}
}
