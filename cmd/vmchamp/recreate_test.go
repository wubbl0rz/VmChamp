package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// start and scratch take --recreate, and --rebuild no more.
func TestStartFlagsRecreate(t *testing.T) {
	for _, name := range []string{"start", "scratch"} {
		recreate = false
		fl := startFlags(name)
		if fl.Lookup("rebuild") != nil {
			t.Errorf("%s still has --rebuild", name)
		}
		if err := fl.Parse([]string{"--recreate", "myapp"}); err != nil {
			t.Fatal(err)
		}
		if !recreate || fl.Arg(0) != "myapp" {
			t.Errorf("%s --recreate myapp: recreate %v, args %q", name, recreate, fl.Args())
		}
		if err := startFlags(name).Parse([]string{"--rebuild"}); err == nil {
			t.Errorf("%s --rebuild: no error", name)
		}
	}
	recreate = false
}

// planRecreate: a running machine is refused with the commands that
// stop and recreate it; a stopped one goes, /work and the home stay
// (a scratch machine has no /work); the features' layer is anew only
// with features; without a machine nothing goes.
func TestPlanRecreate(t *testing.T) {
	dir := t.TempDir()
	p := project.At(dir)
	running := &engine.Machine{Name: p.VM(), State: "running"}
	stopped := &engine.Machine{Name: p.VM(), State: "exited"}
	if !running.Running() || stopped.Running() {
		t.Fatal("the machines' states")
	}

	_, err := planRecreate(p, running, []string{"docker"})
	if err == nil {
		t.Fatal("a running machine was not refused")
	}
	msg := err.Error() // no colour: not a terminal
	first, fix, _ := strings.Cut(msg, "\n")
	if first != p.Name+" is running: --recreate replaces only a stopped machine" {
		t.Errorf("error %q", first)
	}
	// Not the current directory's project: by its dir.
	if want := "  vmchamp stop " + dir + " && vmchamp start --recreate " + dir; fix != want {
		t.Errorf("fix %q, want %q", fix, want)
	}

	r, err := planRecreate(p, stopped, []string{"docker"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.replace || !r.layer || !slices.Equal(r.kept, []string{"/work", p.VMHome()}) {
		t.Errorf("stopped: %+v", r)
	}
	if got, want := ui.Plain(r.result(p.Name)), "recreated "+p.Name+" · features installed anew · kept /work and "+p.VMHome(); got != want {
		t.Errorf("result %q, want %q", got, want)
	}

	r, _ = planRecreate(p, stopped, nil)
	if r.layer {
		t.Error("no features, yet a layer anew")
	}
	if got, want := ui.Plain(r.result(p.Name)), "recreated "+p.Name+" · kept /work and "+p.VMHome(); got != want {
		t.Errorf("result %q, want %q", got, want)
	}

	r, _ = planRecreate(p, nil, []string{"docker"})
	if r.replace {
		t.Error("no machine, yet one to replace")
	}
	if got, want := ui.Plain(r.result(p.Name)), "created "+p.Name+" · features installed anew"; got != want {
		t.Errorf("result %q, want %q", got, want)
	}

	s := project.Scratch("try")
	r, _ = planRecreate(s, &engine.Machine{Name: s.VM(), State: "exited"}, nil)
	if !slices.Equal(r.kept, []string{s.VMHome()}) {
		t.Errorf("scratch kept %q", r.kept)
	}
	_, err = planRecreate(s, &engine.Machine{Name: s.VM(), State: "running"}, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "\n  vmchamp stop try && vmchamp scratch --recreate try") {
		t.Errorf("scratch running: %v", err)
	}
}

// Without a terminal, start names the command that replaces an
// outdated machine without asking, start --recreate (stop first if it
// runs), and what stays; so does the hint at a newer base.
func TestRecreateHint(t *testing.T) {
	other := &project.Project{Name: "app", Dir: t.TempDir()}
	scratch := project.Scratch("toy")
	for _, c := range []struct {
		p       *project.Project
		running bool
		want    string
	}{
		{other, false, "vmchamp start --recreate " + other.Dir + " replaces it, /work and the home stay"},
		{other, true, "vmchamp stop " + other.Dir + " && vmchamp start --recreate " + other.Dir + " replaces it, /work and the home stay"},
		{scratch, false, "vmchamp scratch --recreate toy replaces it, the home stays"},
	} {
		if got := ui.Plain(recreateHint(c.p, c.running)); got != c.want {
			t.Errorf("%s running %v: %q, want %q", c.p.Name, c.running, got, c.want)
		}
	}
	m := &engine.Machine{State: "running"}
	if got := ui.Plain(newerBaseHint(scratch, m)); got != "a newer base is ready · vmchamp stop toy && vmchamp scratch --recreate toy rebuilds toy on it" {
		t.Errorf("newer base, running: %q", got)
	}
}
