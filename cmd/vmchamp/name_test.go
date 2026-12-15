package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestTakenBy(t *testing.T) {
	proj := &engine.Machine{Labels: map[string]string{engine.ProjectLabel: "/src/app"}}
	scratch := &engine.Machine{Labels: map[string]string{engine.ScratchLabel: "true"}}
	odd := &engine.Machine{Labels: map[string]string{}}
	app, other, tmp := &project.Project{Dir: "/src/app"}, &project.Project{Dir: "/x/app"}, project.Scratch("app")
	for _, c := range []struct {
		p    *project.Project
		m    *engine.Machine
		want string
	}{
		{app, proj, ""},
		{other, proj, "/src/app"},
		{tmp, proj, "/src/app"},
		{tmp, scratch, ""},
		{app, scratch, "scratch"},
		{app, odd, "a machine not made by this vmchamp"},
	} {
		if got := takenBy(c.p, c.m); got != c.want {
			t.Errorf("takenBy(%q, %v) = %q, want %q", c.p.Dir, c.m.Labels, got, c.want)
		}
	}
}

// Without a terminal, rm refuses (naming --yes) another project, a scratch
// machine, any machine of its own, and a kept home alone: it would ask, so it
// never proceeds silently.
func TestConfirmRm(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	here, other, kept := t.TempDir(), t.TempDir(), t.TempDir()
	task := ui.NewTask("x", time.Now())
	defer task.Stop()
	stopped, running := &engine.Machine{State: "stopped"}, &engine.Machine{State: "running"}

	// kept has a home on the host but no machine: rm goes on, keeping it.
	t.Chdir(kept)
	withHome := &project.Project{Dir: kept, Name: "kept"}
	home, _ := withHome.HomeDir()
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(here)
	for _, c := range []struct {
		p    *project.Project
		m    *engine.Machine
		fail bool
	}{
		{&project.Project{Dir: here, Name: "here"}, nil, false},
		{&project.Project{Dir: here, Name: "here"}, stopped, true},
		{&project.Project{Dir: here, Name: "here"}, running, true},
		{project.Scratch("tmp"), nil, true},
		{&project.Project{Dir: other, Name: "other"}, nil, true},
	} {
		ok, dir, err := confirmRm(context.Background(), task, c.p, c.m, false)
		if ok == c.fail || (err != nil) != c.fail || dir != "" {
			t.Errorf("rm %s %v: %v, %q, %v", c.p.Name, c.m, ok, dir, err)
		}
	}
	t.Chdir(kept)
	if ok, dir, err := confirmRm(context.Background(), task, withHome, nil, false); ok || dir != "" || err == nil ||
		!strings.Contains(err.Error(), "no terminal to answer: Remove "+withHome.Name+" (its home)?") || !strings.Contains(err.Error(), "pass --yes") {
		t.Errorf("rm with a home, no terminal: %v, %q, %v", ok, dir, err)
	}
}

// saveAs saves p's settings under p's name, as setup does.
func saveAs(t *testing.T, p *project.Project) {
	t.Helper()
	path, _ := p.SettingsFile()
	where := p.Dir
	if where == "" {
		where = "the scratch machine " + p.Name
	}
	if err := (&settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Distro: "debian"}).Save(path, where); err != nil {
		t.Fatal(err)
	}
}

// A name saved in another project's settings is taken even before it has a
// machine: two projects of one name would be stuck.
func TestNameTakenSaved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := &project.Project{Dir: "/x/a/app", Name: "app"}, &project.Project{Dir: "/x/b/app", Name: "app"}
	saveAs(t, a)
	saveAs(t, project.Scratch("tmp"))
	if got := nameTaken(b, nil)("app"); got != "/x/a/app" {
		t.Errorf("app for b taken by %q", got)
	}
	if got := nameTaken(a, nil)("app"); got != "" {
		t.Errorf("app for a, its own, taken by %q", got)
	}
	if got := nameTaken(b, nil)("tmp"); got != "scratch" {
		t.Errorf("tmp taken by %q", got)
	}
	if got := freeName("app", nameTaken(b, nil)); got != "app-2" {
		t.Errorf("free name %q", got)
	}
	if got := nameTaken(project.Scratch("tmp"), nil)("tmp"); got != "" {
		t.Errorf("tmp for itself taken by %q", got)
	}
}

// Way out for a project whose name another took: setup renames it while it
// has no machine; rm removes it without touching the other's machine or ssh
// config.
func TestNameTakenWayOut(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := &project.Project{Dir: "/x/a/app", Name: "app"}, &project.Project{Dir: "/x/b/app", Name: "app"}
	saveAs(t, a)
	saveAs(t, b)
	ms := []engine.Machine{{Name: a.VM(), Labels: map[string]string{engine.ProjectLabel: a.Dir}}}
	engine.MarkSetup(ms[0].Labels) // of this setup, as the backends label it
	if nameFixed(b, true, ms) {
		t.Error("b's name fixed without a machine")
	}
	if !nameFixed(a, true, ms) {
		t.Error("a's name not fixed with its machine")
	}
	if !nameFixed(project.Scratch("tmp"), true, nil) {
		t.Error("a scratch machine's name not fixed with settings")
	}
	_, err := own(b, &ms[0])
	var taken *takenError
	if !errors.As(err, &taken) || !strings.Contains(err.Error(), "taken by /x/a/app") {
		t.Errorf("own: %v", err)
	}
	if ownsSSHConfig(b, nil, true) || ownsSSHConfig(b, nil, false) {
		t.Error("b owns a's ssh config")
	}
	if !ownsSSHConfig(a, &ms[0], false) {
		t.Error("a does not own its ssh config")
	}
	lone := &project.Project{Dir: "/x/c/lone", Name: "lone"}
	if !ownsSSHConfig(lone, nil, false) {
		t.Error("an ssh config of no one else's name is not lone's")
	}
}
