package skill_test

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// Every vmchamp-* helper the machine skill names is one a machine
// has: vmchamp-info, -open, -copy, -forward, -notify, -desktop (feature
// desktop), -confirm, -plasma (feature desktop-gpu) and the editors'
// commands.
func TestMachineHelpers(t *testing.T) {
	have := []string{skill.MachineName}
	for _, c := range []string{plan.InfoCommand, plan.OpenCommand, plan.CopyCommand, plan.ForwardCommand, plan.NotifyCommand, guest.DesktopCommand, plan.ConfirmCommand, guest.PlasmaCommand} {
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

// Every @group the skills name is one vmchamp ships (a fixed group, a
// distro family's, @distro) or one of a built-in feature's.
func TestSkillGroups(t *testing.T) {
	distros := map[string][]string{}
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		n, _, _ := strings.Cut(d.Name, "-")
		distros[strings.TrimRight(n, "0123456789")] = []string{"example.org"}
	}
	have := map[string]bool{"@name": true} // the skill's placeholder
	for _, g := range egress.ShippedGroups(distros, "debian") {
		have[g.Name] = true
	}
	fs, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.Filter != nil {
			for g := range f.Filter.Groups {
				have["@"+g] = true
			}
		}
	}
	re := regexp.MustCompile(`@[a-z][a-z0-9-]*`)
	for kind, s := range map[string]string{"host": skill.Host, "machine": skill.Machine} {
		for _, g := range re.FindAllString(s, -1) {
			if !have[g] {
				t.Errorf("the %s skill names %s, which is no group", kind, g)
			}
		}
	}
}

// The host skill lists exactly the keys setup KEY=VALUE takes, in their
// order, and names every key of vmchamp self config.
func TestHostKeys(t *testing.T) {
	_, rest, ok := strings.Cut(skill.Host, "; keys: `")
	if !ok {
		t.Fatal("the host skill lists no setup keys")
	}
	list, _, _ := strings.Cut(rest, "`")
	if got, want := strings.Fields(list), settings.SetupKeys(); !slices.Equal(got, want) {
		t.Errorf("setup keys in the host skill: %q, want %q", got, want)
	}
	for _, k := range config.Keys {
		if !strings.Contains(skill.Host, "`"+k.Name+"`") {
			t.Errorf("the host skill does not name the self config key %s", k.Name)
		}
	}
}

// Both skills' "Features (…, the user's own)" list names exactly the
// built-in features.
func TestSkillFeatureList(t *testing.T) {
	builtin, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for name := range builtin {
		want = append(want, name)
	}
	slices.Sort(want)
	re := regexp.MustCompile(`Features \(([^)]*), the user's\s+own\)`)
	for kind, s := range map[string]string{"host": skill.Host, "machine": skill.Machine} {
		m := re.FindStringSubmatch(s)
		if m == nil {
			t.Errorf("the %s skill has no list \"Features (..., the user's own)\"", kind)
			continue
		}
		got := strings.Split(m[1], ", ")
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("the %s skill lists the features %q, built in are %q", kind, got, want)
		}
	}
}
