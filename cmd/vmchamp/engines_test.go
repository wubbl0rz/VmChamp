package main

import (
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

// fakeUnixEngine serves a fake Docker or Podman of identity id on
// dir/sub/e.sock with stopped containers ctrs (name → project directory). It
// returns the unix:// host.
func fakeUnixEngine(t *testing.T, dir, sub, id string, podman bool, ctrs map[string]string) string {
	t.Helper()
	return fakeUnixEngineLog(t, dir, sub, id, podman, ctrs, nil)
}

// fakeUnixEngineLog also logs each non-GET request to changes as
// "METHOD path"; container removals succeed.
func fakeUnixEngineLog(t *testing.T, dir, sub, id string, podman bool, ctrs map[string]string, changes *engineLog) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
		t.Fatal(err)
	}
	setup := engine.SetupValue()
	sock := filepath.Join(dir, sub, "e.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if changes != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
			changes.add(r.Method + " " + p)
		}
		switch {
		case r.Method == http.MethodDelete && strings.Contains(p, "/containers/") && changes != nil:
			w.WriteHeader(http.StatusNoContent)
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
				// This run's setup's, as the backend labels them.
				cs = append(cs, fmt.Sprintf(`{"Id":"x","Names":["/%s"],"Image":"img","State":"exited","Labels":{"vmchamp.machine":"true","vmchamp.persist":"true","vmchamp.project":%q,%q:%q}}`, n, dir, engine.SetupLabel, setup))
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

// engineSockDir is short enough for unix sockets (108 bytes); $TMPDIR may be
// long.
func engineSockDir(t *testing.T) string {
	d, err := os.MkdirTemp("/tmp", "vmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// The engine a project's settings record is used (useEngine) whatever
// DOCKER_HOST says; a different DOCKER_HOST gets one note naming both.
func TestSavedEngineUsed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix:///y/docker.sock")
	engineNoteOnce = sync.Once{}
	// Afterwards, the run's engine as before (target pins one).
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
	note.Reset()
	defer useEngine(p, s, &note)()
	if note.Len() != 0 {
		t.Errorf("again: %q", note.String())
	}

	// Through target, as every command finds its project: the saved one.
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

// A $VMCHAMP_ENGINE other than vm is refused by every host command before it
// does anything; help pages and completion do not read it.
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
	for _, args := range [][]string{{"status"}, {"start"}, {"ls"}, {"rm"}, {"stop"}, {"self", "status"}, {"self", "repair"}, {"setup"}, {"filter"}} {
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

// recordEngine on container settings without an engine picks the one the
// machine is on; without a machine the only one that answers, else the first.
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
	// DOCKER_HOST counts as a named engine, so name both as known ones
	// instead.
	t.Setenv("DOCKER_HOST", dockerHost)
	defer engine.UseEndpoint(engine.Endpoint{Host: dockerHost, Source: "test"})()
	engine.AddKnownEndpoints(engine.Endpoint{Host: podmanHost, Source: engine.SettingsSource})
	path, _ := p.SettingsFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &settings.Settings{Name: "app", Backend: engine.BackendContainer}
	if err := recordEngine(context.Background(), p, s, path, p.Dir); err != nil {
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
	if err := recordEngine(context.Background(), p, s, path, p.Dir); err != nil || s.EngineHost != podmanHost {
		t.Errorf("again: %s %v", s.EngineHost, err)
	}
	// No machine: DOCKER_HOST's alone.
	other := &project.Project{Dir: t.TempDir(), Name: "other"}
	opath, _ := other.SettingsFile()
	os2 := &settings.Settings{Name: "other", Backend: engine.BackendContainer}
	if err := recordEngine(context.Background(), other, os2, opath, other.Dir); err != nil || os2.EngineHost != dockerHost || os2.Engine != engine.KindDocker {
		t.Errorf("no machine: %s %s %v", os2.Engine, os2.EngineHost, err)
	}
	vm := &settings.Settings{Backend: engine.BackendVM}
	if err := recordEngine(context.Background(), other, vm, opath, other.Dir); err != nil || vm.EngineHost != "" {
		t.Errorf("vm: %+v %v", vm, err)
	}
}

// savedEngine reads the engine even from settings that do not load.
func TestSavedEngine(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.toml")
	os.WriteFile(f, []byte("backend = \"container\"\nengine = \"podman\"\nengine_host = \"unix:///run/user/1/podman/podman.sock\"\nbogus\n"), 0o600)
	if ep, ok := savedEngine(f); !ok || ep.Host != "unix:///run/user/1/podman/podman.sock" || ep.Kind != "podman" {
		t.Errorf("%+v %v", ep, ok)
	}
	os.WriteFile(f, []byte("backend = \"container\"\nengine_host = \"ssh://x\"\n"), 0o600)
	if _, ok := savedEngine(f); ok {
		t.Error("ssh")
	}
}

// hostName: an engine elsewhere is refused for container machines, so fakes
// claim this host.
func hostName() string {
	h, _ := os.Hostname()
	return h
}

// rootlessOpts: rootful Podman is refused for container machines.
func rootlessOpts(podman bool) string {
	if podman {
		return `["name=rootless"]`
	}
	return `[]`
}
