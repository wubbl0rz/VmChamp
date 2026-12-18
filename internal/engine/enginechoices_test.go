package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noPrograms makes lookPath find the programs named, none else.
func noPrograms(t *testing.T, found ...string) {
	old := lookPath
	lookPath = func(name string) (string, error) {
		for _, f := range found {
			if f == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = old })
}

// deadSocket is a socket at dir/sub/name nobody listens on (connection refused).
func deadSocket(t *testing.T, dir, sub, name string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, sub, name)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	return sock
}

// rootlessDocker is a fake rootless Docker (refused) on a socket in dir/rl.
func rootlessDocker(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "rl"), 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "rl", "e.sock")
	serveEngine(t, sock, func(w http.ResponseWriter, r *http.Request) {
		info := fmt.Sprintf(`{"ID":"RL1","Name":%q,"SecurityOptions":["name=rootless"]}`, thisHostName())
		if !engineMeta(w, r, dockerVersion, info) {
			noSuchContainer(w)
		}
	})
	return sock
}

// describe is choices as "docker unix://… · podman not installed".
func describe(cs []Candidate) string {
	var ds []string
	for _, c := range cs {
		d := c.Kind + " " + c.Host
		if c.Missing != "" {
			d = c.Kind + " " + c.Missing
		}
		if c.Refused != "" {
			d += " refused"
		}
		ds = append(ds, d)
	}
	return strings.Join(ds, " · ")
}

// setup's engine list: always Docker's, then Podman's. Answering usable
// engines (a daemon behind two sockets once, the named one first); a
// refused one left out; a kind without a usable one once, with why.
// EngineCandidates (start without a record) stays the named one alone.
func TestEngineChoices(t *testing.T) {
	linuxTexts(t)
	t.Setenv("XDG_RUNTIME_DIR", sockDir(t))
	freshClients(t)
	noPrograms(t)
	dir := sockDir(t)
	dockerSock := unixEngine(t, dir, "docker", "DOCKER1", false)
	podmanSock := unixEngine(t, dir, "podman", "/home/u/storage", true)
	rootless := rootlessDocker(t, dir)
	link := filepath.Join(dir, "docker.sock")
	if err := os.Symlink(dockerSock, link); err != nil {
		t.Fatal(err)
	}
	noConfig(t, rootless, dockerSock, link, refusedSocket(t), podmanSock)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cs := EngineChoices(ctx)
	if got, want := describe(cs), "docker unix://"+dockerSock+" · podman unix://"+podmanSock; got != want {
		t.Fatalf("choices %s, want %s", got, want)
	}
	if !cs[0].Usable() || cs[0].Name() != "docker 29.1.0" {
		t.Errorf("docker: %+v", cs[0])
	}
	if cs[1].String() != "podman 5.4.2 (rootless) at unix://"+podmanSock || !cs[1].Caps().RootlessPodman() {
		t.Errorf("podman: %+v", cs[1])
	}

	// Named: first of its kind, and not again among the default sockets'.
	t.Setenv("DOCKER_HOST", "unix://"+podmanSock)
	cs = EngineChoices(ctx)
	if got, want := describe(cs), "docker unix://"+dockerSock+" · podman unix://"+podmanSock; got != want {
		t.Errorf("named: %s, want %s", got, want)
	}
	if !cs[1].Named() || cs[0].Named() {
		t.Errorf("named: %+v", cs)
	}
	if cs, err := EngineCandidates(ctx); err != nil || describe(cs) != "podman unix://"+podmanSock {
		t.Errorf("candidates, named: %+v %v", cs, err)
	}

	// Only the refused rootless Docker answers; Podman is not there.
	t.Setenv("DOCKER_HOST", "")
	noConfig(t, rootless)
	if got, want := describe(EngineChoices(ctx)), "docker rootless only · podman not installed"; got != want {
		t.Errorf("refused: %s, want %s", got, want)
	}
	// Start without a usable engine still names the refused one.
	if _, err := EngineCandidates(ctx); err == nil || !strings.Contains(err.Error(), "rootless Docker is not supported") {
		t.Errorf("candidates, refused: %v", err)
	}

	// Docker's socket there but nobody answering; podman installed
	// without a socket.
	noPrograms(t, "podman", "docker")
	noConfig(t, deadSocket(t, dir, "dead", "docker.sock"))
	cs = EngineChoices(ctx)
	if got, want := describe(cs), "docker not running · podman not running"; got != want {
		t.Errorf("down: %s, want %s", got, want)
	}
	// The hints say only that they are off, no start command.
	if cs[0].Hint != "docker is not running" || cs[1].Hint != "podman is not running" {
		t.Errorf("hints: %q, %q", cs[0].Hint, cs[1].Hint)
	}
	noPrograms(t)
	if cs = EngineChoices(ctx); cs[1].Hint != "podman is not installed: install it, then run vmchamp setup again" {
		t.Errorf("hint, not installed: %q", cs[1].Hint)
	}
	// No socket at all, Docker installed: still a (grey) choice.
	noPrograms(t, "docker")
	noConfig(t)
	if got, want := describe(EngineChoices(ctx)), "docker not running · podman not installed"; got != want {
		t.Errorf("no socket: %s, want %s", got, want)
	}
}

// Why a kind is missing, without asking engines: refused ones (in a VM of
// their own, rootful Podman), denied sockets, a socket elsewhere than an
// engine for machines would be.
func TestMissingWhy(t *testing.T) {
	linuxTexts(t)
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	none := func(string) (string, error) { return "", errors.New("no") }
	desktop := Candidate{Endpoint: Endpoint{Host: "unix:///home/u/.docker/run/docker.sock", Kind: KindDocker}, Refused: "the engine runs … in a VM of its own",
		short: refusalShort(engineKind{elsewhere: "docker-desktop", otherKernel: true})}
	rootful := Candidate{Endpoint: Endpoint{Host: "unix:///run/podman/podman.sock", Kind: KindPodman}, Refused: errRootfulPodman.Error(),
		short: refusalShort(engineKind{podman: true})}
	denied := &os.PathError{Op: "dial", Path: "/var/run/docker.sock", Err: os.ErrPermission}
	for i, c := range []struct {
		cs    []Candidate
		fails []probeFail
		want  string
	}{
		{[]Candidate{desktop, rootful}, nil, "docker in its own VM · podman rootful only"},
		{nil, []probeFail{{Endpoint{Host: "unix:///var/run/docker.sock"}, denied}, {Endpoint{Host: "unix:///run/user/1000/podman/podman.sock"}, denied}},
			"docker no access · podman no access"},
		// Rootful Podman's dead socket and the user's: the user's says it.
		{nil, []probeFail{{Endpoint{Host: "unix:///run/podman/podman.sock"}, denied}, {Endpoint{Host: "unix:///run/user/1000/podman/podman.sock"}, errors.New("refused")}},
			"docker not installed · podman not running"},
	} {
		if got := describe(engineChoices(c.cs, c.fails, none)); got != c.want {
			t.Errorf("%d: %s\nwant %s", i, got, c.want)
		}
	}
}
