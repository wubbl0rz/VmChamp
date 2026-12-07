package main

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// A machine of a higher MachineRev (or a container of a higher
// ContainerRev) is refused, saying which vmchamp to install; one of
// this rev, an older one or one without the labels (older) is not.
func TestMadeByNewer(t *testing.T) {
	rev, crev := strconv.Itoa(plan.MachineRev), engine.ContainerRev
	up := func(s string) string { n, _ := strconv.Atoi(s); return strconv.Itoa(n + 1) }
	down := func(s string) string { n, _ := strconv.Atoi(s); return strconv.Itoa(n - 1) }
	this := version.String()
	for _, c := range []struct {
		name    string
		backend string
		labels  map[string]string
		want    string // the error, "" none
	}{
		{"this rev", engine.BackendVM, map[string]string{machineRevLabel: rev, builtByLabel: "1.4.2"}, ""},
		{"older rev", engine.BackendVM, map[string]string{machineRevLabel: down(rev), builtByLabel: "0.1.0"}, ""},
		{"no labels", engine.BackendVM, nil, ""},
		{"newer rev", engine.BackendVM, map[string]string{machineRevLabel: up(rev), builtByLabel: "1.4.2"},
			"myapp was made by vmchamp 1.4.2, this is " + this + ": install vmchamp 1.4.2 or newer"},
		{"newer rev, a development build's", engine.BackendVM, map[string]string{machineRevLabel: up(rev), builtByLabel: "dev-3516242ab12c"},
			"myapp was made by vmchamp dev-3516242ab12c (machine rev " + up(rev) + ", this one has " + rev + "), this is " + this + ": install a newer vmchamp"},
		{"newer rev, no built-by", engine.BackendVM, map[string]string{machineRevLabel: up(rev)},
			"myapp was made by a newer vmchamp (machine rev " + up(rev) + ", this one has " + rev + "), this is " + this + ": install a newer vmchamp"},
		{"newer container rev", engine.BackendContainer, map[string]string{machineRevLabel: rev, engine.ContainerRevLabel: up(crev), builtByLabel: "2.0.0"},
			"myapp was made by vmchamp 2.0.0, this is " + this + ": install vmchamp 2.0.0 or newer"},
		{"older container rev", engine.BackendContainer, map[string]string{machineRevLabel: rev, engine.ContainerRevLabel: down(crev)}, ""},
		{"container rev on a vm says nothing", engine.BackendVM, map[string]string{engine.ContainerRevLabel: up(crev)}, ""},
		{"no number", engine.BackendVM, map[string]string{machineRevLabel: "x"}, ""},
	} {
		m := &engine.Machine{Name: "vmchamp-myapp", Backend: c.backend, Labels: c.labels}
		got := ""
		if err := madeByNewer("myapp", m); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s: %q\nwant %q", c.name, got, c.want)
		}
	}
	if madeByNewer("x", nil) != nil {
		t.Error("no machine: no error")
	}
}

// status's line of such a machine: an error with the fix.
func TestNewerStatusLine(t *testing.T) {
	m := &engine.Machine{Backend: engine.BackendVM, Labels: map[string]string{machineRevLabel: strconv.Itoa(plan.MachineRev + 3), builtByLabel: "1.4.2"}}
	var e *newerError
	if !errors.As(madeByNewer("myapp", m), &e) {
		t.Fatal("not refused")
	}
	if d, h := e.detail(), e.hint(); d != "made by vmchamp 1.4.2 (machine rev "+strconv.Itoa(plan.MachineRev+3)+"), this is "+version.String()+": not started nor replaced by this one" ||
		h != "install vmchamp 1.4.2 or newer (vmchamp self upgrade)" {
		t.Errorf("detail %q, hint %q", d, h)
	}
}

// machineDiff does not call a newer machine outdated (which start would
// replace with older contents): it says it is newer.
func TestMachineDiffNewer(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &settings.Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048, DiskGiB: settings.DefaultDiskGiB, Network: engine.NetInternet}
	p := project.Scratch("myapp")
	m := &engine.Machine{Backend: engine.BackendVM, Labels: map[string]string{plan.HashLabel: "other", machineRevLabel: strconv.Itoa(plan.MachineRev + 1), builtByLabel: "9.0.0"}}
	why, rs, err := machineDiff(p, s, m)
	if err == nil || !strings.Contains(err.Error(), "install vmchamp 9.0.0 or newer") || len(why) > 0 || rs.any() {
		t.Errorf("newer: %v, %v, %v", why, rs, err)
	}
	m.Labels[machineRevLabel] = strconv.Itoa(plan.MachineRev)
	if why, _, err := machineDiff(p, s, m); err != nil || len(why) == 0 {
		t.Errorf("this rev, other hash: %v, %v (want outdated)", why, err)
	}
}

// status's image line names the vmchamp that made the machine.
func TestImageAgeBuiltBy(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	built := now.Add(-3 * 24 * time.Hour).Format(time.RFC3339)
	line := func(built string) string {
		_, l, _ := imageAge(built, "1.4.2", engine.Base{}, now, "")
		return ui.Plain(l)
	}
	if got := line(built); got != "built 3d ago · made by vmchamp 1.4.2" {
		t.Errorf("image line: %q", got)
	}
	old := now.Add(-6 * 24 * time.Hour).Format(time.RFC3339)
	if got := line(old); got != "built 6d ago · made by vmchamp 1.4.2 · start offers a rebuild at 7 days" {
		t.Errorf("image line: %q", got)
	}
	if got := line(""); got != "built at an unknown time · made by vmchamp 1.4.2" {
		t.Errorf("image line: %q", got)
	}
}
