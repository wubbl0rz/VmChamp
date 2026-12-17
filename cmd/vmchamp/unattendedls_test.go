package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

func TestLsMachines(t *testing.T) {
	dir := t.TempDir()
	ms := []engine.Machine{
		{Name: "vmchamp-zed", State: "running", Backend: engine.BackendContainer, Labels: map[string]string{engine.ProjectLabel: dir}},
		{Name: "someone-elses", State: "running", Backend: engine.BackendContainer},
		{Name: "vmchamp-try", State: "exited", Backend: engine.BackendVM, Labels: map[string]string{engine.ScratchLabel: "true"}},
	}
	got := lsMachines(ms, false)
	want := []lsMachine{
		{Name: "try", Machine: "vmchamp-try", Scratch: true, State: "stopped", Backend: engine.BackendVM},
		{Name: "zed", Machine: "vmchamp-zed", Dir: dir, State: "running", Backend: engine.BackendContainer},
	}
	if !slices.Equal(got, want) {
		t.Errorf("lsMachines = %+v, want %+v", got, want)
	}
	if got := lsMachines(ms, true); !slices.Equal(got, want[:1]) {
		t.Errorf("lsMachines scratch = %+v, want %+v", got, want[:1])
	}
	if got := lsMachines(nil, false); got == nil || len(got) != 0 {
		t.Errorf("lsMachines(nil) = %#v, want an empty list (JSON [])", got)
	}
}

// An error other than an engine down is the message alone.
func TestLsEngineError(t *testing.T) {
	e := lsEngineError(errors.New("boom"))
	if e == nil || e.Message != "could not list the containers: boom" || e.Engine != "" {
		t.Errorf("lsEngineError = %+v", e)
	}
}

// ls names the engine of each machine only when they are on more than one.
func TestLsEngines(t *testing.T) {
	ctr := func(host string) engine.Machine {
		return engine.Machine{Backend: engine.BackendContainer, Engine: engine.Endpoint{Host: host}}
	}
	a, b := "unix:///run/a/docker.sock", "unix:///run/b/podman.sock"
	if n := lsEngines([]engine.Machine{ctr(a), ctr(a)}); n != 1 {
		t.Errorf("one engine: %d", n)
	}
	if n := lsEngines([]engine.Machine{ctr(a), ctr(b), {Backend: engine.BackendVM}}); n != 2 {
		t.Errorf("two engines: %d", n)
	}
}

func TestLsWhere(t *testing.T) {
	home := t.TempDir()
	for dir, want := range map[string]string{
		home + "/repos/app": "~/repos/app · container",
		"/srv/app":          "/srv/app · container",
	} {
		m := engine.Machine{Name: "vmchamp-app", Backend: engine.BackendContainer, Labels: map[string]string{engine.ProjectLabel: dir}}
		if got := lsWhere(&m, home); got != want {
			t.Errorf("%s: got %q, want %q", dir, got, want)
		}
	}
	scratch := engine.Machine{Name: "vmchamp-try", Backend: engine.BackendContainer, Labels: map[string]string{engine.ScratchLabel: "true"}}
	if got := lsWhere(&scratch, home); got != "scratch · container" {
		t.Errorf("scratch: got %q", got)
	}
}
