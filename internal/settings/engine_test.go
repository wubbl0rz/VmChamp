package settings

import (
	"strings"
	"testing"
)

// F2: a container's settings record its engine (engine, engine_host);
// a VM's neither save nor read them; settings without them are not
// recorded yet.
func TestEngineSettings(t *testing.T) {
	s := &Settings{Name: "app", Backend: "container", Network: "internet", Engine: "podman", EngineHost: "unix:///run/user/1000/podman/podman.sock"}
	b := s.Format("/src/app")
	if !strings.Contains(string(b), "\nengine = \"podman\"\nengine_host = \"unix:///run/user/1000/podman/podman.sock\"\n") {
		t.Errorf("format:\n%s", b)
	}
	got, err := Parse(b)
	if err != nil || got.Engine != "podman" || got.EngineHost != s.EngineHost {
		t.Fatalf("parse: %+v %v", got, err)
	}
	// Not recorded yet: no lines, nothing read.
	s.Engine, s.EngineHost = "", ""
	if b := s.Format("/src/app"); strings.Contains(string(b), "engine") {
		t.Errorf("unrecorded:\n%s", b)
	}
	if got, err := Parse([]byte("backend = \"container\"\n")); err != nil || got.EngineHost != "" {
		t.Errorf("old settings: %+v %v", got, err)
	}
	// A VM's: neither.
	vm := &Settings{Backend: "vm", CPUs: 2, MemMiB: 2048, Engine: "docker", EngineHost: "unix:///var/run/docker.sock"}
	if b := vm.Format("/x"); strings.Contains(string(b), "engine") {
		t.Errorf("vm:\n%s", b)
	}
	if got, err := Parse([]byte("backend = \"container\"\nengine = \"lxd\"\n")); err == nil {
		t.Errorf("engine lxd: %+v", got)
	}
	if got, err := Parse([]byte("backend = \"container\"\nengine_host = \"ssh://h\"\n")); err == nil {
		t.Errorf("engine_host ssh: %+v", got)
	}
}
