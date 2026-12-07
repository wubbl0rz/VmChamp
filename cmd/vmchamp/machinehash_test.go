package main

import (
	"maps"
	"strconv"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// A machine from the base gets its hash, the image and its ref, and
// which vmchamp made it (madeByLabels).
func TestBaseSourceLabels(t *testing.T) {
	const ref, eng = "vmchamp-base:abc", "docker:7e1c"
	base := &baseSource{base: engine.Base{ID: "img1", Built: "b"}, engine: eng}
	want := map[string]string{plan.HashLabel: "h", imageLabel: "img1", builtLabel: "b", engineLabel: eng, refLabel: ref,
		builtByLabel: version.String(), machineRevLabel: strconv.Itoa(plan.MachineRev)}
	if got := base.labels("h", ref); !maps.Equal(got, want) {
		t.Errorf("labels from the base: %v", got)
	}
}

// A new vmchamp whose base differs, of the same plan.MachineRev, keeps
// the machine: its hash is the same, and the record of its own ref going
// (the new base replaced it) is no newer image.
func TestNewBuildKeepsMachine(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := &project.Project{Name: "app", Dir: "/src/app", User: "dev", UID: 1000, GID: 1000}
	s := &settings.Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048, DiskGiB: 20, Network: engine.NetInternet}
	hash := machineHash(p, s, nil)
	const eng = "docker:b"
	oldRef := "vmchamp-base:old"
	if err := engine.SetBase(eng, oldRef, engine.Base{ID: "img1", Owner: "o"}, false); err != nil {
		t.Fatal(err)
	}
	l := map[string]string{plan.HashLabel: hash, imageLabel: "img1", engineLabel: eng, refLabel: oldRef}
	for k, v := range s.VM() {
		l[engine.SettingLabel(k)] = v
	}
	m := &engine.Machine{Labels: l, Backend: engine.BackendVM}
	// The new vmchamp builds the base of its own ref, which replaces the
	// owner's other records.
	if err := engine.SetBase(eng, baseRef(p, s), engine.Base{ID: "img2", Owner: "o"}, true); err != nil {
		t.Fatal(err)
	}
	if why, rs := replaceReasons(m, s, "champ", machineHash(p, s, nil), ""); why != nil || rs.any() {
		t.Errorf("new build: %q %+v", why, rs)
	}
	// Other features do replace it.
	other := plan.FeatureSet{{Name: "x", Hash: "h"}}
	if why, _ := replaceReasons(m, s, "champ", machineHash(p, s, other), ""); len(why) != 1 {
		t.Errorf("other features: %q", why)
	}
}

// Another user name (vmchamp's config) outdates the machine, saying so
// once: its hash differs too, which is no second reason.
func TestUserNameOutdates(t *testing.T) {
	s := &settings.Settings{Backend: engine.BackendContainer, Network: engine.NetInternet}
	p := &project.Project{Name: "app", Dir: "/src/app", User: "champ", UID: 1000, GID: 1000}
	l := map[string]string{plan.HashLabel: machineHash(p, s, nil), userLabel: "champ"}
	for k, v := range s.VM() {
		l[engine.SettingLabel(k)] = v
	}
	l[engine.ContainerRevLabel] = engine.ContainerRev
	m := &engine.Machine{Labels: l, Backend: engine.BackendContainer}
	if why, _ := replaceReasons(m, s, p.User, machineHash(p, s, nil), ""); why != nil {
		t.Errorf("same user: %q", why)
	}
	p.User = "alice"
	why, _ := replaceReasons(m, s, p.User, machineHash(p, s, nil), "")
	if len(why) != 1 || why[0] != "user name champ → alice" {
		t.Errorf("other user: %q", why)
	}
}
