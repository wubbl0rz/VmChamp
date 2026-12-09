package skill_test

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// Every vmchamp-* helper the machine skill names is one a machine
// has: vmchamp-info, -open, -copy, -forward, -notify and the editors' commands.
func TestMachineHelpers(t *testing.T) {
	have := []string{skill.MachineName}
	for _, c := range []string{plan.InfoCommand, plan.OpenCommand, plan.CopyCommand, plan.ForwardCommand, plan.NotifyCommand} {
		have = append(have, path.Base(c))
	}
	for _, e := range bridge.Editors {
		have = append(have, e.Command)
	}
	named := map[string]bool{}
	for _, h := range regexp.MustCompile(`vmchamp-[a-z]+`).FindAllString(skill.Machine, -1) {
		named[h] = true
		if !slices.Contains(have, h) {
			t.Errorf("the machine skill names %s, which no machine has", h)
		}
	}
	for _, h := range have[1:6] {
		if !named[h] {
			t.Errorf("the machine skill does not name %s", h)
		}
	}
	if !strings.Contains(skill.Machine, "vmchamp-info filter test") {
		t.Error("the machine skill lacks vmchamp-info filter test")
	}
}
