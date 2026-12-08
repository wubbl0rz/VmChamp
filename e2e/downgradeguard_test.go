//go:build vmlive

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestDowngradeGuard: a vm machine records which vmchamp made it
// (vmchamp.built-by, vmchamp.machine-rev) and status shows it on the
// image line; once its record says a newer vmchamp of a higher
// MachineRev made it, start refuses it (saying which vmchamp to
// install) and leaves it as it is, and status shows it as an error.
func TestDowngradeGuard(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") || syscall.Access("/dev/kvm", 6) != nil {
		t.Skip("no vm backend")
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "dng"})
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
		return
	}
	path := filepath.Join(m.vmDir(), "machine.json")
	var by string
	st.check("labels", func(t *testing.T) {
		l := vmLabels(t, path)
		by = l["vmchamp.built-by"]
		if !strings.HasPrefix(by, "dev") || l["vmchamp.machine-rev"] != strconv.Itoa(plan.MachineRev) {
			t.Errorf("labels: built-by %q, machine-rev %q", by, l["vmchamp.machine-rev"])
		}
		// The image line only with --verbose while the base is not due.
		out := m.must(t, cmdTimeout, "status", "--verbose")
		if !hasWords(out, "vmchamp "+by) {
			t.Errorf("status's image line lacks vmchamp %s:\n%s", by, indent(out))
		}
	})
	if !st.step("stop", func(t *testing.T) { m.must(t, cmdTimeout, "stop") }) {
		return
	}
	// As a newer vmchamp would have made it.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	labels := raw["labels"].(map[string]any)
	labels["vmchamp.built-by"] = "9.9.9"
	labels["vmchamp.machine-rev"] = strconv.Itoa(plan.MachineRev + 1)
	newer, _ := json.Marshal(raw)
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	// The words of the refusal: cmd/vmchamp/madeby_test.go.
	st.check("start refused", func(t *testing.T) {
		out, err := m.run(t, cmdTimeout, "start", "--detach")
		wantRefused(t, "start", out, err, m.name, "9.9.9")
		if s := m.statusJSON(t); s.State != "stopped" {
			t.Errorf("start went on: the machine is %q", s.State)
		}
		if after, _ := os.ReadFile(path); string(after) != string(newer) {
			t.Error("start changed the machine's record")
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the machine is gone: %v", err)
		}
	})
	st.check("status error", func(t *testing.T) {
		// status says it as an error; unattended status as made_by_newer,
		// neither outdated nor resized.
		out, err := m.run(t, cmdTimeout, "status")
		if exitCode(err) == 0 || !hasTag(out, "error") || !hasWords(out, "9.9.9") {
			t.Errorf("status: %v:\n%s", err, indent(out))
		}
		s := m.statusJSON(t)
		if n := s.MadeByNewer; n == nil || n.By != "9.9.9" || n.Kind != "machine" || n.Rev != plan.MachineRev+1 || n.ThisRev != plan.MachineRev ||
			len(s.Outdated) != 0 || len(s.Resize) != 0 {
			t.Errorf("unattended status: made_by_newer %+v, outdated %q, resize %q", n, s.Outdated, s.Resize)
		}
		if after, _ := os.ReadFile(path); string(after) != string(newer) {
			t.Error("status changed the machine's record")
		}
	})
	// Back to this vmchamp's, for the cleanup's rm.
	os.WriteFile(path, b, 0o600)
}

func vmLabels(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s.Labels
}
