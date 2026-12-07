package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// fakeUnixEngine is a fake engine on the socket dir/sub/e.sock: a Docker
// (or Podman) of identity id with the stopped vmchamp containers ctrs
// (name → project directory). It returns the socket's unix:// host.
func fakeUnixEngine(t *testing.T, dir, sub, id string, podman bool, ctrs map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, sub, "e.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(p, "/info"):
			fmt.Fprintf(w, `{"ID":%q,"Name":%q,"DockerRootDir":%q,"SecurityOptions":%s}`, id, hostName(), id, rootlessOpts(podman))
		case strings.HasSuffix(p, "/version") && podman:
			fmt.Fprint(w, `{"Version":"5.4.2","Components":[{"Name":"Podman Engine","Version":"5.4.2"}]}`)
		case strings.HasSuffix(p, "/version"):
			fmt.Fprint(w, `{"Version":"29.1.0","Components":[{"Name":"Engine","Version":"29.1.0"}]}`)
		case strings.HasSuffix(p, "/containers/json"):
			var cs []string
			for n, dir := range ctrs {
				cs = append(cs, fmt.Sprintf(`{"Id":"x","Names":["/%s"],"Image":"img","State":"exited","Labels":{"vmchamp.machine":"true","vmchamp.project":%q}}`, n, dir))
			}
			fmt.Fprint(w, "["+strings.Join(cs, ",")+"]")
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"No such container"}`)
		}
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return "unix://" + sock
}

// engineSockDir is a temp dir short enough for unix sockets (108 bytes):
// in /tmp, as $TMPDIR may be long.
func engineSockDir(t *testing.T) string {
	d, err := os.MkdirTemp("/tmp", "vmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// F2: the engine a project's settings record is the run's engine
// (useEngine), whatever DOCKER_HOST says; a DOCKER_HOST at another engine
// gets a note once, naming both.
func TestSavedEngineUsed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix:///y/docker.sock")
	engineNoteOnce = sync.Once{}
	// Last: the run's engine as before (target pins one).
	defer engine.UseEndpoint(engine.Endpoint{})()
	p := &project.Project{Dir: t.TempDir(), Name: "app"}
	s := &settings.Settings{Name: "app", Backend: engine.BackendContainer, Engine: engine.KindPodman, EngineHost: "unix:///x/podman/podman.sock"}
	var note strings.Builder
	defer useEngine(p, s, &note)()
	ep, err := engine.HostEndpoint()
	if err != nil || ep.Host != s.EngineHost || ep.Source != engine.SettingsSource || ep.Kind != engine.KindPodman {
		t.Errorf("run's engine: %+v %v", ep, err)
	}
	want := "$DOCKER_HOST names unix:///y/docker.sock, but app's machine is on podman at unix:///x/podman/podman.sock (its settings): vmchamp uses that one"
	if !strings.Contains(note.String(), want) {
		t.Errorf("note %q, want %q", note.String(), want)
	}
	// Once a run.
	note.Reset()
	defer useEngine(p, s, &note)()
	if note.Len() != 0 {
		t.Errorf("again: %q", note.String())
	}

	// Through target (every command finds its project so): the saved one.
	path, _ := p.SettingsFile()
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "unix:///z/other.sock")
	before, _ := engine.HostEndpoint()
	got, err := target(context.Background(), p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if ep, _ := engine.HostEndpoint(); ep.Host != s.EngineHost {
		t.Errorf("target %s: engine %+v (before %+v)", got.Name, ep, before)
	}
	// A vm project's settings: nothing recorded, nothing used.
	vm := &settings.Settings{Backend: engine.BackendVM, CPUs: 1, MemMiB: 512}
	if restore := useEngine(p, vm, &note); restore == nil {
		t.Error("no restore")
	}
}

// A $VMCHAMP_ENGINE other than vm is refused by every command on the
// host, before it does anything, with the one value it takes and the fix
// below; help pages and completion do not read it.
func TestEngineEnvRefused(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv("VMCHAMP_ENGINE", "docker")
	t.Chdir(t.TempDir())
	want := "error: VMCHAMP_ENGINE=\"docker\" is not a value vmchamp takes: the only one is vm (vm bases built in the builder VM)\n" +
		"  unset VMCHAMP_ENGINE · or export VMCHAMP_ENGINE=vm\n"
	for _, args := range [][]string{{"status"}, {"start"}, {"ls"}, {"rm"}, {"stop"}, {"self", "status"}, {"self", "repair"}, {"setup"}, {"filter"}, {"network"}} {
		stdout, stderr, code := runMain(t, args...)
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("vmchamp %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, stdout, stderr)
		}
	}
	for _, args := range [][]string{{"status", "--help"}, {"completion", "bash"}} {
		if _, stderr, code := runMain(t, args...); code != 0 || strings.Contains(stderr, "VMCHAMP_ENGINE") {
			t.Errorf("vmchamp %s: exit %d: %s", strings.Join(args, " "), code, stderr)
		}
	}
}

// F2: a container's settings without an engine get the one the
// project's machine already is on; without a machine the only one that
// answers, of several the first (no terminal) or the one picked.
func TestRecordEngine(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	dir := engineSockDir(t)
	proj := t.TempDir()
	p := &project.Project{Dir: proj, Name: "app"}
	dockerHost := fakeUnixEngine(t, dir, "docker", "D1", false, nil)
	podmanHost := fakeUnixEngine(t, dir, "podman", "/home/u/storage", true, map[string]string{p.VM(): proj})
	// Docker first, as /var/run/docker.sock is: DOCKER_HOST is a named
	// engine, so name them as known ones instead.
	t.Setenv("DOCKER_HOST", dockerHost)
	defer engine.UseEndpoint(engine.Endpoint{Host: dockerHost, Source: "test"})()
	engine.AddKnownEndpoints(engine.Endpoint{Host: podmanHost, Source: engine.SettingsSource})
	path, _ := p.SettingsFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &settings.Settings{Name: "app", Backend: engine.BackendContainer}
	if err := recordEngine(context.Background(), p, s, path, p.Dir, false); err != nil {
		t.Fatal(err)
	}
	defer engine.UseEndpoint(engine.Endpoint{Host: dockerHost, Source: "test"})()
	if s.Engine != engine.KindPodman || s.EngineHost != podmanHost {
		t.Errorf("recorded %s %s, want podman at %s (where the machine is)", s.Engine, s.EngineHost, podmanHost)
	}
	saved, err := settings.Load(path)
	if err != nil || saved.Engine != engine.KindPodman || saved.EngineHost != podmanHost {
		t.Errorf("saved %+v %v", saved, err)
	}
	// Recorded: kept, whatever answers.
	if err := recordEngine(context.Background(), p, s, path, p.Dir, false); err != nil || s.EngineHost != podmanHost {
		t.Errorf("again: %s %v", s.EngineHost, err)
	}
	// No machine: DOCKER_HOST's (named) alone.
	other := &project.Project{Dir: t.TempDir(), Name: "other"}
	opath, _ := other.SettingsFile()
	os2 := &settings.Settings{Name: "other", Backend: engine.BackendContainer}
	if err := recordEngine(context.Background(), other, os2, opath, other.Dir, true); err != nil || os2.EngineHost != dockerHost || os2.Engine != engine.KindDocker {
		t.Errorf("no machine: %s %s %v", os2.Engine, os2.EngineHost, err)
	}
	// A vm: nothing.
	vm := &settings.Settings{Backend: engine.BackendVM}
	if err := recordEngine(context.Background(), other, vm, opath, other.Dir, true); err != nil || vm.EngineHost != "" {
		t.Errorf("vm: %+v %v", vm, err)
	}
}

// setup's question when several engines answer: by number, Enter the
// first, anything else asked again.
func TestAskEngine(t *testing.T) {
	cands := []engine.Candidate{
		{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"},
		{Endpoint: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Rootless: true},
	}
	for in, want := range map[string]int{"\n": 0, "2\n": 1, "x\n3\n2\n": 1} {
		var out strings.Builder
		got, err := askEngine(context.Background(), bufio.NewReader(strings.NewReader(in)), &out, cands)
		if err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
		if !strings.Contains(out.String(), "2  podman 5.4.2 (rootless) at unix:///run/user/1000/podman/podman.sock") {
			t.Errorf("%q: %s", in, out.String())
		}
	}
}

// savedEngine reads a settings file's engine, also of settings that do
// not load.
func TestSavedEngine(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.conf")
	os.WriteFile(f, []byte("backend=container\nengine=podman\nengine_host=unix:///run/user/1/podman/podman.sock\nbogus\n"), 0o600)
	if ep, ok := savedEngine(f); !ok || ep.Host != "unix:///run/user/1/podman/podman.sock" || ep.Kind != "podman" {
		t.Errorf("%+v %v", ep, ok)
	}
	os.WriteFile(f, []byte("backend=container\nengine_host=ssh://x\n"), 0o600)
	if _, ok := savedEngine(f); ok {
		t.Error("ssh")
	}
}

// hostName is this host's name: a fake engine says it is on this host
// (an engine elsewhere is refused for container machines).
func hostName() string {
	h, _ := os.Hostname()
	return h
}

// rootlessOpts are a fake engine's SecurityOptions: rootless for Podman
// (rootful Podman is refused for container machines).
func rootlessOpts(podman bool) string {
	if podman {
		return `["name=rootless"]`
	}
	return `[]`
}
