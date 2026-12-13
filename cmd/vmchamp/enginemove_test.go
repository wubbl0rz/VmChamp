package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// engineLog records the changes a fake engine was asked for.
type engineLog struct {
	mu sync.Mutex
	rs []string
}

func (l *engineLog) add(r string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rs = append(l.rs, r)
}

func (l *engineLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.rs, "\n")
}

func (l *engineLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rs = nil
}

// Changing the engine in setup removes the old machine on its own engine
// (Docker, while the run already uses Podman), keeping the home. Declined:
// nothing is removed and the settings revert to the machine's engine.
func TestMoveEngine(t *testing.T) {
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "DOCKER_CONFIG"} {
		t.Setenv(k, t.TempDir())
	}
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_CONTEXT", "")
	dir := engineSockDir(t)
	proj := t.TempDir()
	p := &project.Project{Dir: proj, Name: "app", User: "u"}
	var oldLog, newLog engineLog
	dockerHost := fakeUnixEngineLog(t, dir, "docker", "D1", false, map[string]string{p.VM(): proj}, &oldLog)
	podmanHost := fakeUnixEngineLog(t, dir, "podman", "/home/u/storage", true, nil, &newLog)
	t.Setenv("DOCKER_HOST", podmanHost)
	defer engine.UseEndpoint(engine.Endpoint{Host: podmanHost, Source: "test"})()
	engine.AddKnownEndpoints(engine.Endpoint{Host: dockerHost, Source: engine.SettingsSource})
	home, err := p.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(kept, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, _ := p.SettingsFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	newSettings := func() *settings.Settings {
		s := &settings.Settings{Name: "app", Backend: engine.BackendContainer, Distro: "debian", Network: engine.NetAll, Engine: engine.KindPodman, EngineHost: podmanHost}
		if err := s.Save(path, p.Dir); err != nil {
			t.Fatal(err)
		}
		return s
	}

	s := newSettings()
	ms, _, _ := installedMachines(ctx)
	m := otherEngineMachine(p, s, ms)
	if m == nil || m.Engine.Host != dockerHost {
		t.Fatalf("the machine on the old engine: %+v of %+v", m, ms)
	}
	var q string
	var out strings.Builder
	moved, err := moveEngine(p, s, m, path, p.Dir, engineMove{
		confirm: func(s string) (bool, error) { q = s; return true, nil },
		remove:  func(m *engine.Machine) error { return removeMachine(ctx, p, m) },
		kind:    func(engine.Endpoint) string { return engine.KindDocker },
		out:     &out,
	})
	if err != nil || !moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	wantQ := "app is on docker at " + dockerHost + ". Recreate it on podman at " + podmanHost + " now? /work and /home/u stay, everything else is rebuilt (Docker data too)"
	if !strings.HasPrefix(q, wantQ) {
		t.Errorf("question %q,\nwant %q…", q, wantQ)
	}
	if !strings.Contains(oldLog.String(), "DELETE ") || !strings.Contains(oldLog.String(), "/containers/"+p.VM()) {
		t.Errorf("old engine: no removal of %s:\n%s", p.VM(), oldLog.String())
	}
	if strings.Contains(newLog.String(), "DELETE") {
		t.Errorf("new engine asked to remove:\n%s", newLog.String())
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "mine\n" {
		t.Errorf("the home's file after the move: %q %v", b, err)
	}
	if saved, err := settings.Load(path); err != nil || saved.EngineHost != podmanHost || saved.Engine != engine.KindPodman {
		t.Errorf("settings after the move: %+v %v", saved, err)
	}
	if !strings.Contains(out.String(), "removed its machine on docker at "+dockerHost) {
		t.Errorf("out: %q", out.String())
	}

	oldLog.reset()
	s = newSettings()
	out.Reset()
	moved, err = moveEngine(p, s, m, path, p.Dir, engineMove{
		confirm: func(string) (bool, error) { return false, nil },
		remove:  func(*engine.Machine) error { t.Error("removed, though declined"); return nil },
		kind:    func(engine.Endpoint) string { return engine.KindDocker },
		out:     &out,
	})
	if err != nil || moved {
		t.Fatalf("declined: moved %v, %v", moved, err)
	}
	if saved, err := settings.Load(path); err != nil || saved.EngineHost != dockerHost || saved.Engine != engine.KindDocker {
		t.Errorf("settings after no: %+v %v", saved, err)
	}
	if ep, _ := engine.HostEndpoint(); ep.Host != dockerHost {
		t.Errorf("run's engine after no: %+v", ep)
	}
	if !strings.Contains(out.String(), "stays on docker at "+dockerHost) || !strings.Contains(out.String(), "vmchamp setup") {
		t.Errorf("out: %q", out.String())
	}
	if oldLog.String() != "" {
		t.Errorf("declined, but the old engine was asked:\n%s", oldLog.String())
	}

	// Machine already on the recorded engine: nothing to move.
	s.Engine, s.EngineHost = engine.KindDocker, dockerHost
	if m := otherEngineMachine(p, s, ms); m != nil {
		t.Errorf("on its engine: %+v", m)
	}
	vm := &settings.Settings{Backend: engine.BackendVM}
	if m := otherEngineMachine(p, vm, ms); m != nil {
		t.Errorf("vm: %+v", m)
	}
}

// Without a recorded engine, setup proposes the machine's engine, else the
// usable one $DOCKER_HOST names, else the first usable one; never a
// refused or missing one.
func TestProposeEngine(t *testing.T) {
	p := &project.Project{Dir: "/p/app", Name: "app"}
	docker := engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"}
	podman := engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Rootless: true}
	rootful := engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Refused: "rootful Podman is not supported"}
	missing := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not installed"}
	named := engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///tmp/p.sock", Kind: engine.KindPodman, Source: "$DOCKER_HOST"}, Version: "podman 5.4.2", Rootless: true}
	mine := engine.Machine{Name: p.VM(), Backend: engine.BackendContainer, Engine: podman.Endpoint, Labels: map[string]string{engine.ProjectLabel: p.Dir}}
	theirs := engine.Machine{Name: p.VM(), Backend: engine.BackendContainer, Engine: podman.Endpoint, Labels: map[string]string{engine.ProjectLabel: "/p/other"}}
	for i, c := range []struct {
		ms      []engine.Machine
		choices []engine.Candidate
		want    string
	}{
		{nil, []engine.Candidate{docker, podman}, docker.Host},
		{nil, []engine.Candidate{rootful, podman, docker}, podman.Host},
		{[]engine.Machine{mine}, []engine.Candidate{docker, podman}, podman.Host},
		{[]engine.Machine{theirs}, []engine.Candidate{docker, podman}, docker.Host},
		{nil, []engine.Candidate{rootful}, ""},
		{nil, []engine.Candidate{missing, podman}, podman.Host},
		{nil, []engine.Candidate{docker, named}, named.Host},
		{nil, []engine.Candidate{missing, missing}, ""},
	} {
		_, host, ok := proposeEngine(p, c.ms, c.choices)
		if host != c.want || ok != (c.want != "") {
			t.Errorf("%d: %q %v, want %q", i, host, ok, c.want)
		}
	}
}
