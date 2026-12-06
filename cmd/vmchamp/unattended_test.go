package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// vmchamp unattended has its own help page: the overview names it once,
// in a sentence, not among the commands; no shell's completion has it;
// vmchamp approve is gone.
func TestUnattendedHidden(t *testing.T) {
	var ov bytes.Buffer
	overview(&ov)
	if strings.Count(ov.String(), "unattended") != 2 || strings.Contains(ov.String(), "\n  unattended") || strings.Contains(ov.String(), "approve") {
		t.Errorf("the overview names it other than in its sentence:\n%s", ov.String())
	}
	for _, c := range compCommands() {
		if strings.Contains(c.name, "unattended") || c.name == "approve" || slices.Contains(c.args, "unattended") {
			t.Errorf("completion has %+v", c)
		}
	}
	for sh, gen := range compShells {
		var b bytes.Buffer
		if err := gen(&b, compCommands()); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "unattended") {
			t.Errorf("the %s completion names unattended", sh)
		}
	}
	for _, name := range []string{"approve", "unattended approve"} {
		if _, ok := findDoc(name); ok {
			t.Errorf("vmchamp %s is still documented", name)
		}
	}
	for name, want := range map[string][]string{
		"unattended":        {"Usage: vmchamp unattended <command>", "  status ", "JSON"},
		"unattended status": {"Usage: vmchamp unattended status [name | dir]", "JSON"},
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

// unattended status: what a program reads, as JSON.
func TestStateOf(t *testing.T) {
	p := isolatedProject(t)
	st, err := stateOf(p, "/home/u", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "none" || st.Settings || st.Name != p.Name || st.Machine != p.VM() || st.Scratch {
		t.Errorf("no machine: %+v", st)
	}
	if !slices.Equal(st.SSH.Aliases, []string{p.Name, p.Name + ".open"}) || st.SSH.Config != "/home/u/.ssh/vmchamp/"+p.Name+".conf" {
		t.Errorf("ssh: %+v", st.SSH)
	}
	if st.Paths["settings"] == "" || st.Paths["home"] == "" || st.Paths["bridge_log"] == "" {
		t.Errorf("paths: %v", st.Paths)
	}
	s := &settings.Settings{Backend: engine.BackendDocker, Network: engine.NetAll}
	m := &engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendDocker,
		Labels:       map[string]string{engine.SettingLabel("network"): engine.NetInternet},
		PortMappings: []engine.PortMapping{{Guest: 22, Host: 40022, Protocol: "tcp"}}}
	st, err = stateOf(p, "/home/u", s, m)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "stopped" || !st.Settings || st.Backend != engine.BackendDocker || st.Network != engine.NetInternet || st.SSH.Port != 40022 {
		t.Errorf("stopped machine: %+v", st)
	}
	if len(st.Outdated) == 0 {
		t.Errorf("a machine without labels is not outdated: %+v", st)
	}
	m.State = "running"
	if st, _ = stateOf(p, "/home/u", s, m); st.State != "running" {
		t.Errorf("running: %q", st.State)
	}
	// Lists are lists, never null.
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "null") {
		t.Errorf("JSON with null: %s", b)
	}
	if strings.Contains(string(b), "made_by_newer") {
		t.Errorf("made_by_newer of a machine of an older vmchamp: %s", b)
	}
	// One a newer vmchamp made: said so, with the fix, as the downgrade
	// guard says it; neither outdated nor resized.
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
