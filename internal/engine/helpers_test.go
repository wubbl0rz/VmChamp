package engine

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

func init() {
	// Locks are let go of at once in tests: no waiter needs to sleep long.
	lockPollMax = 20 * time.Millisecond
}

// sockDir is a temp dir with a short path: a socket path has a limit
// of about 100 bytes, which t.TempDir's long names may pass.
func sockDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// The version answers of fake engines.
const (
	dockerVersion = `{"Version":"29.1.0","ApiVersion":"1.47","Components":[{"Name":"Engine","Version":"29.1.0"}]}`
	podmanVersion = `{"Version":"5.4.2","Components":[{"Name":"Podman Engine","Version":"5.4.2"}]}`
)

// serveEngine serves h as a fake engine (Docker's API) until the test
// ends: on the Unix socket sock, or on TCP with sock "". It returns the
// engine's host (unix://…, tcp://…).
func serveEngine(t *testing.T, sock string, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	host := "tcp://" + srv.Listener.Addr().String()
	if sock != "" {
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		srv.Listener.Close()
		srv.Listener, host = l, "unix://"+sock
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return host
}

// engineClient is a client of a fake engine that serves h (serveEngine).
func engineClient(t *testing.T, h http.HandlerFunc) *docker.Client {
	t.Helper()
	cli, err := docker.NewClient(serveEngine(t, "", h))
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

// engineMeta answers r if it is a _ping, a version (with version) or an
// info (with info); it tells whether it did.
func engineMeta(w http.ResponseWriter, r *http.Request, version, info string) bool {
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/_ping"):
		io.WriteString(w, "OK")
	case strings.HasSuffix(p, "/version"):
		io.WriteString(w, version)
	case strings.HasSuffix(p, "/info"):
		io.WriteString(w, info)
	default:
		return false
	}
	return true
}

// inspected is the container r inspects (…/containers/<name>/json), ""
// if it is no inspect.
func inspected(r *http.Request) string {
	parts := strings.Split(r.URL.Path, "/")
	if n := len(parts); n > 3 && parts[n-3] == "containers" && parts[n-1] == "json" {
		return parts[n-2]
	}
	return ""
}

// noSuchContainer is an engine's answer for a container it does not have.
func noSuchContainer(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	io.WriteString(w, `{"message":"No such container"}`)
}

// useDocker makes dockerClient return cli until the test ends.
func useDocker(t *testing.T, cli *docker.Client) {
	dockerMu.Lock()
	old := dockerCli
	dockerCli = cli
	dockerMu.Unlock()
	t.Cleanup(func() {
		dockerMu.Lock()
		dockerCli = old
		dockerMu.Unlock()
	})
}

// writeExe writes data to path as an executable that parallel tests can
// run at once: a cp writes it, so no fork of this process (another
// test's) holds it open for writing, which makes its exec fail with
// ETXTBSY ("text file busy").
func writeExe(t *testing.T, path string, data []byte) {
	t.Helper()
	src, err := os.CreateTemp(t.TempDir(), "exe")
	if err != nil {
		t.Fatal(err)
	}
	_, err = src.Write(data)
	if cerr := src.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", src.Name(), path).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
