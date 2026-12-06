package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// unixEngine is a fake engine on a Unix socket in dir/sub: a Docker of
// ID id (podman: a Podman of graph root id) that lists the containers
// names (all vmchamp's, stopped) and inspects them. It returns the
// socket's path.
func unixEngine(t *testing.T, dir, sub, id string, podman bool, names ...string) string {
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
			if podman {
				fmt.Fprintf(w, `{"ID":"","Name":%q,"DockerRootDir":%q,"SecurityOptions":["name=rootless"]}`, thisHostName(), id)
			} else {
				fmt.Fprintf(w, `{"ID":%q,"Name":%q}`, id, thisHostName())
			}
		case strings.HasSuffix(p, "/version"):
			if podman {
				fmt.Fprint(w, `{"Version":"5.4.2","Components":[{"Name":"Podman Engine","Version":"5.4.2"}]}`)
			} else {
				fmt.Fprint(w, `{"Version":"29.1.0","Components":[{"Name":"Engine","Version":"29.1.0"}]}`)
			}
		case strings.HasSuffix(p, "/containers/json"):
			var cs []string
			for _, n := range names {
				cs = append(cs, fmt.Sprintf(`{"Id":"x","Names":["/%s"],"Image":"img","State":"exited","Labels":{"vmchamp.machine":"true"}}`, n))
			}
			fmt.Fprint(w, "["+strings.Join(cs, ",")+"]")
		default:
			parts := strings.Split(p, "/")
			for _, n := range names {
				if len(parts) > 1 && parts[len(parts)-2] == n && parts[len(parts)-1] == "json" {
					fmt.Fprint(w, ctrJSON(n, "exited"))
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"No such container"}`)
		}
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return sock
}

// freshClients forgets the run's engine clients and known engines for
// the test.
func freshClients(t *testing.T) {
	dockerMu.Lock()
	oldClis, oldCli := dockerClis, dockerCli
	dockerClis, dockerCli = map[string]*docker.Client{}, nil
	dockerMu.Unlock()
	knownMu.Lock()
	oldKnown := known
	known = nil
	knownMu.Unlock()
	t.Cleanup(func() {
		dockerMu.Lock()
		dockerClis, dockerCli = oldClis, oldCli
		dockerMu.Unlock()
		knownMu.Lock()
		known = oldKnown
		knownMu.Unlock()
	})
}

// sockDir is a temp dir with a short path: a socket path has a limit
// of about 100 bytes.
func sockDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "vmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// F2: rootless Podman next to Docker. DockerMachines lists the machines
// of every engine it knows, each with the engine it is on; a machine's
// backend (BackendOf) acts on that engine; a recorded engine
// (UseEndpoint, as a project's settings make it) is the one the backend
// uses, whatever DOCKER_HOST says.
func TestEngineOfMachine(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	freshClients(t)
	dir := sockDir(t)
	dockerSock := unixEngine(t, dir, "docker", "DOCKER1", false, "vmchamp-a")
	podmanSock := unixEngine(t, dir, "podman", "/home/u/.local/share/containers/storage", true, "vmchamp-b")
	noConfig(t, dockerSock, podmanSock)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ms, err := DockerMachines(ctx)
	if err != nil || len(ms) != 2 {
		t.Fatalf("machines of both engines: %+v %v", ms, err)
	}
	on := map[string]string{}
	for _, m := range ms {
		on[m.Name] = m.Engine.Host
	}
	if on["vmchamp-a"] != "unix://"+dockerSock || on["vmchamp-b"] != "unix://"+podmanSock {
		t.Errorf("engines: %v", on)
	}
	// The run's engine is Docker (the first default socket): its backend
	// does not find the Podman machine, the machine's own does.
	if m, err := (DockerBackend{}).VM(ctx, io0, "vmchamp-b"); err != nil || m != nil {
		t.Errorf("run's engine finds the other's machine: %+v %v", m, err)
	}
	for _, m := range ms {
		if m.Name != "vmchamp-b" {
			continue
		}
		if got, err := BackendOf(&m).VM(ctx, io0, "vmchamp-b"); err != nil || got == nil || got.Engine.Host != "unix://"+podmanSock {
			t.Errorf("BackendOf: %+v %v", got, err)
		}
	}

	// Recorded Podman, DOCKER_HOST at Docker: Podman's, and a conflict to tell.
	t.Setenv("DOCKER_HOST", "unix://"+dockerSock)
	rec := RecordedEndpoint(KindPodman, "unix://"+podmanSock)
	pinEndpoint(t, rec)
	if m, err := (DockerBackend{}).VM(ctx, io0, "vmchamp-b"); err != nil || m == nil {
		t.Errorf("recorded engine, DOCKER_HOST another: %+v %v", m, err)
	}
	if m, _ := (DockerBackend{}).VM(ctx, io0, "vmchamp-a"); m != nil {
		t.Errorf("DOCKER_HOST's machine on the recorded engine: %+v", m)
	}
	if named, ok := NamedConflict(rec); !ok || named.Source != "$DOCKER_HOST" || named.Host != "unix://"+dockerSock {
		t.Errorf("conflict: %+v %v", named, ok)
	}
	// ls (DockerMachines) still lists both.
	if ms, err := DockerMachines(ctx); err != nil || len(ms) != 2 {
		t.Errorf("machines with a recorded engine: %+v %v", ms, err)
	}
	t.Setenv("DOCKER_HOST", "unix://"+podmanSock)
	if _, ok := NamedConflict(rec); ok {
		t.Error("DOCKER_HOST at the recorded engine is no conflict")
	}
	t.Setenv("DOCKER_HOST", "")
	if _, ok := NamedConflict(rec); ok {
		t.Error("none named is no conflict")
	}
}

var io0 = discard{}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// A known engine from a project's settings (AddKnownEndpoints) is listed
// too; one daemon behind two sockets once; one that does not answer is
// left out without an error.
func TestKnownEndpoints(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	freshClients(t)
	dir := sockDir(t)
	dockerSock := unixEngine(t, dir, "docker", "DOCKER1", false, "vmchamp-a")
	extra := unixEngine(t, dir, "x", "/srv/podman", true, "vmchamp-c")
	link := filepath.Join(dir, "docker.sock")
	if err := os.Symlink(dockerSock, link); err != nil {
		t.Fatal(err)
	}
	noConfig(t, dockerSock, link, refusedSocket(t))
	AddKnownEndpoints(Endpoint{Host: "unix://" + extra, Source: SettingsSource, Kind: KindPodman})
	if eps := KnownEndpoints(); len(eps) != 3 {
		t.Errorf("known: %+v", eps) // docker (the link is it), refused, extra
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ms, err := DockerMachines(ctx)
	if err != nil || len(ms) != 2 {
		t.Fatalf("machines: %+v %v", ms, err)
	}
	cs, err := EngineCandidates(ctx)
	if err != nil || len(cs) != 1 || cs[0].Kind != KindDocker || !strings.Contains(cs[0].String(), "docker 29.1.0 at unix://") {
		t.Errorf("candidates: %+v %v", cs, err)
	}
}

// F3: the hint for a socket the user may not open fits the engine:
// Docker's group for Docker, never for Podman: rootful Podman's socket
// is root's, the hint is rootless Podman.
func TestPermissionHints(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("HOME", "/home/u")
	for _, c := range []struct {
		host, want, not string
	}{
		{"unix:///var/run/docker.sock", "group docker", ""},
		{"unix:///run/podman/podman.sock", "rootful Podman needs root: use rootless Podman instead (systemctl --user enable --now podman.socket", "group docker"},
		{"unix:///run/user/1000/podman/podman.sock", "your own rootless Podman", "group docker"},
		{"unix:///home/u/.colima/default/docker.sock", "group docker", ""},
	} {
		got := PermissionHint(Endpoint{Host: c.host})
		if !strings.Contains(got, c.want) || c.not != "" && strings.Contains(got, c.not) {
			t.Errorf("%s: %q", c.host, got)
		}
	}
	// A recorded kind wins over the path.
	if got := PermissionHint(Endpoint{Host: "tcp://10.0.0.1:2375", Kind: KindPodman}); strings.Contains(got, "group docker") {
		t.Errorf("recorded podman: %q", got)
	}
	if got := StartHint(Endpoint{Host: "unix:///run/user/1000/podman/podman.sock"}); !strings.Contains(got, "systemctl --user enable --now podman.socket") || !strings.Contains(got, "loginctl enable-linger") {
		t.Errorf("start rootless podman: %q", got)
	}
	if got := StartHint(Endpoint{Host: "unix:///var/run/docker.sock"}); got != "start it: sudo systemctl start docker" {
		t.Errorf("start docker: %q", got)
	}
}

// F3, end to end: the docker backend's error for rootful Podman's
// socket (not the user's) says rootless Podman, not group docker.
func TestDeniedPodmanSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root connects to any socket")
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	freshClients(t)
	dir := sockDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "podman"), 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "podman", "podman.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	noConfig(t, sock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dockerClient(ctx)
	if err == nil || !PermissionDenied(err) {
		t.Fatalf("denied: %v", err)
	}
	if msg := err.Error(); strings.Contains(msg, "group docker") || !strings.Contains(msg, "rootless Podman") {
		t.Errorf("hint: %v", err)
	}
	// The builder's way (useBuilder) too.
	if _, err := useBuilder(err, false); err == nil || strings.Contains(err.Error(), "group docker") {
		t.Errorf("useBuilder: %v", err)
	}
}

// The recorded engine that does not answer: the error names it and how
// to start it; no other engine stands in.
func TestRecordedEngineDown(t *testing.T) {
	freshClients(t)
	dir := sockDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "podman"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	gone := "unix://" + filepath.Join(dir, "podman", "podman.sock")
	pinEndpoint(t, RecordedEndpoint(KindPodman, gone))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := dockerClient(ctx)
	if err == nil {
		t.Fatal("no error")
	}
	msg := err.Error()
	for _, want := range []string{gone + " (the project's settings) does not answer", "the machine is on podman at " + gone, "systemctl --user enable --now podman.socket"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q lacks %q", msg, want)
		}
	}
	if _, ok := DownEndpoint(err); !ok || errors.Is(err, ErrDefaultEngineDown) {
		t.Errorf("down: %v", err)
	}
}

func TestSameHost(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.sock")
	if err := os.WriteFile(real, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.sock")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if !SameHost("unix://"+real, "unix://"+link) || !SameHost("unix://"+dir+"//real.sock", "unix://"+real) {
		t.Error("a link is the same socket")
	}
	if SameHost("unix://"+real, "tcp://127.0.0.1:2375") || !SameHost("tcp://h:1", "tcp://h:1") {
		t.Error("tcp")
	}
}
