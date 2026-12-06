package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// A test binary started with fakeNetdEnv is a netd for the runtime dir
// checks (selfIs reads its argv): it only waits to be killed.
const fakeNetdEnv = "VMCHAMP_TEST_FAKE_NETD"

func init() {
	if os.Getenv(fakeNetdEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// pinEndpoint makes hostEndpoint ep for the test.
func pinEndpoint(t *testing.T, ep Endpoint) {
	pinnedMu.Lock()
	old := pinned
	pinned = &ep
	pinnedMu.Unlock()
	t.Cleanup(func() {
		pinnedMu.Lock()
		pinned = old
		pinnedMu.Unlock()
	})
}

// bannerSSHD listens on 127.0.0.1 and sends sshd's banner to each
// connection, or closes it at once if mute.
func bannerSSHD(t *testing.T, mute bool) int {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !mute {
				io.WriteString(c, "SSH-2.0-fake\r\n")
				time.Sleep(50 * time.Millisecond)
			}
			c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// fakeNetd writes the runtime dir of the container name on eng as
// startContainerNetd does: port and the pidfile of a netd started with
// args (containerNetdArgs' --container, --engine, --forward-fd of port, and
// --control in the dir unless args has its own).
func fakeNetd(t *testing.T, eng, name string, port int, args ...string) {
	t.Helper()
	run, err := containerRunDir(eng, name)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(run, ctrSSHPort), strconv.Itoa(port)+"\n")
	if args == nil {
		args = []string{"--container", name, "--engine", "unix:///e.sock",
			"--forward-fd", "3@127.0.0.1:" + strconv.Itoa(port) + "=10.0.2.15:22"}
	}
	cmd := exec.Command(os.Args[0], append(append([]string{"internal", "netd"}, args...), "--control", filepath.Join(run, ctrNetdCtl))...)
	cmd.Env = append(os.Environ(), fakeNetdEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	writeTestFile(t, filepath.Join(run, ctrNetdPid), strconv.Itoa(cmd.Process.Pid)+"\n")
}

// fakeEngine answers inspect from ctrs (name → the JSON of the
// container) and info and version as a Docker of ID "ENG1"; calls counts
// its requests.
func fakeEngine(t *testing.T, ctrs map[string]string) (calls *atomic.Int32) {
	calls = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprint(w, `{"ID":"ENG1","Name":"h"}`)
		case strings.HasSuffix(r.URL.Path, "/version"):
			fmt.Fprint(w, `{"Version":"27.0.0"}`)
		default:
			parts := strings.Split(r.URL.Path, "/")
			if c, ok := ctrs[parts[len(parts)-2]]; ok && parts[len(parts)-1] == "json" {
				fmt.Fprint(w, c)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"No such container"}`)
		}
	}))
	t.Cleanup(srv.Close)
	cli, err := docker.NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	useDocker(t, cli)
	return calls
}

// ctrJSON is the inspect of a vmchamp container on netd's network.
func ctrJSON(name, status string) string {
	return fmt.Sprintf(`{"Id":"0123abcd","Name":"/%s","State":{"Status":%q,"Running":%t},`+
		`"Config":{"Image":"img","Labels":{"vmchamp.machine":"true","vmchamp.network":"internet"}}}`,
		name, status, status == "running")
}

func readBanner(t *testing.T, c io.ReadWriteCloser) string {
	t.Helper()
	defer c.Close()
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ContainerSSH: with the EngineID kept, a running netd's forward without
// asking the engine; else the engine's look, with one inspect, that keeps
// the EngineID for the next time.
func TestContainerSSHFast(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ep := Endpoint{Host: "unix:///e.sock"}
	pinEndpoint(t, ep)
	calls := fakeEngine(t, map[string]string{"vmchamp-a": ctrJSON("vmchamp-a", "running")})
	fakeNetd(t, "docker:ENG1", "vmchamp-a", bannerSSHD(t, false))
	ctx := context.Background()

	// Nothing kept yet: the engine, once inspect, once EngineID.
	c, m, err := ContainerSSH(ctx, "vmchamp-a")
	if err != nil || c != nil || m == nil || m.SSHPort() == 0 || !m.Running() {
		t.Fatalf("first: %v %+v %v", c, m, err)
	}
	if n := calls.Load(); n != 3 { // inspect, info, version
		t.Errorf("first: %d engine calls, want 3", n)
	}
	if got := cachedEngineID(ep); got != "docker:ENG1" {
		t.Fatalf("kept %q", got)
	}
	// Then the forward, no engine call.
	calls.Store(0)
	c, m, err = ContainerSSH(ctx, "vmchamp-a")
	if err != nil || c == nil || m != nil {
		t.Fatalf("second: %v %+v %v", c, m, err)
	}
	if got := readBanner(t, c); got != "SSH-" {
		t.Errorf("banner %q", got)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("second: %d engine calls", n)
	}
	// Another endpoint has its own.
	if got := cachedEngineID(Endpoint{Host: "unix:///other.sock"}); got != "" {
		t.Errorf("other endpoint: %q", got)
	}
}

// What the forward cannot be trusted for goes to the engine: a port file
// without netd, a netd of another container or endpoint or port, a
// connection closed before the banner (stopping).
func TestContainerSSHStale(t *testing.T) {
	ep := Endpoint{Host: "unix:///e.sock"}
	pinEndpoint(t, ep)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		set  func(t *testing.T)
	}{
		{"no netd", func(t *testing.T) {
			run, _ := containerRunDir("docker:ENG1", "vmchamp-a")
			writeTestFile(t, filepath.Join(run, ctrSSHPort), strconv.Itoa(bannerSSHD(t, false))+"\n")
		}},
		{"another container", func(t *testing.T) {
			p := bannerSSHD(t, false)
			fakeNetd(t, "docker:ENG1", "vmchamp-a", p, "--container", "vmchamp-b", "--engine", ep.Host, "--forward-fd", "3@127.0.0.1:"+strconv.Itoa(p)+"=10.0.2.15:22")
		}},
		{"another engine", func(t *testing.T) {
			p := bannerSSHD(t, false)
			fakeNetd(t, "docker:ENG1", "vmchamp-a", p, "--container", "vmchamp-a", "--engine", "unix:///x.sock", "--forward-fd", "3@127.0.0.1:"+strconv.Itoa(p)+"=10.0.2.15:22")
		}},
		{"another port", func(t *testing.T) {
			p := bannerSSHD(t, false)
			fakeNetd(t, "docker:ENG1", "vmchamp-a", p, "--container", "vmchamp-a", "--engine", ep.Host, "--forward-fd", "3@127.0.0.1:1"+strconv.Itoa(p)+"=10.0.2.15:22")
		}},
		{"closed at once", func(t *testing.T) { fakeNetd(t, "docker:ENG1", "vmchamp-a", bannerSSHD(t, true)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", shortRunDir(t))
			rememberEngineID(ep, "docker:ENG1")
			calls := fakeEngine(t, map[string]string{"vmchamp-a": ctrJSON("vmchamp-a", "exited")})
			tc.set(t)
			c, m, err := ContainerSSH(ctx, "vmchamp-a")
			if err != nil || c != nil || m == nil || m.State != "stopped" || m.HasSSH() {
				t.Errorf("%v %+v %v", c, m, err)
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("%d engine calls, want the inspect", n)
			}
		})
	}
}

// sshMachine: none for a name inspect matched by ID prefix or a container
// not vmchamp's; a kept EngineID that finds no netd for a running machine
// is asked again, and the new one kept.
func TestSSHMachine(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ep := Endpoint{Host: "unix:///e.sock"}
	pinEndpoint(t, ep)
	fakeEngine(t, map[string]string{
		"0123":      ctrJSON("vmchamp-a", "running"),
		"vmchamp-o": `{"Name":"/vmchamp-o","State":{"Status":"running"},"Config":{"Labels":{}}}`,
		"vmchamp-a": ctrJSON("vmchamp-a", "running"),
		"vmchamp-p": `{"Name":"/vmchamp-p","State":{"Status":"paused"},"Config":{"Labels":{"vmchamp.machine":"true","vmchamp.network":"internet"}},` +
			`"NetworkSettings":{"Ports":{"22/tcp":[{"HostIp":"127.0.0.1","HostPort":"32768"}],"80/tcp":null}}}`,
	})
	ctx := context.Background()
	for _, name := range []string{"0123", "vmchamp-o", "vmchamp-gone"} {
		if c, m, err := ContainerSSH(ctx, name); c != nil || m != nil || err != nil {
			t.Errorf("%s: %v %+v %v", name, c, m, err)
		}
	}
	// Paused: not the engine's port (an older vmchamp's), no netd's.
	_, m, err := ContainerSSH(ctx, "vmchamp-p")
	if err != nil || m == nil || m.State != "paused" || m.SSHPort() != 0 || len(m.PortMappings) != 0 {
		t.Errorf("vmchamp-p: %+v %v", m, err)
	}

	rememberEngineID(ep, "docker:OLD")
	fakeNetd(t, "docker:ENG1", "vmchamp-a", bannerSSHD(t, false))
	_, m, err = ContainerSSH(ctx, "vmchamp-a")
	if err != nil || m == nil || m.SSHPort() == 0 || m.NetdDown {
		t.Errorf("vmchamp-a: %+v %v", m, err)
	}
	if got := cachedEngineID(ep); got != "docker:ENG1" {
		t.Errorf("kept %q", got)
	}
}

func TestNetdArgsForward(t *testing.T) {
	ep := Endpoint{Host: "unix:///e.sock"}
	args := containerNetdArgs("vmchamp-a", "/run/x", ctrNetd{mode: NetInternet}, ep, netd.Default, 40022)
	argv := append([]string{"/usr/bin/vmchamp"}, args...)
	if !netdArgsForward(argv, ep, "vmchamp-a", 40022) {
		t.Errorf("its own args: %q", argv)
	}
	for _, tc := range []struct {
		ep   Endpoint
		name string
		port int
	}{
		{Endpoint{Host: "tcp://h:2376"}, "vmchamp-a", 40022},
		{ep, "vmchamp-b", 40022},
		{ep, "vmchamp-a", 4002},
		{ep, "vmchamp-a", 400220},
	} {
		if netdArgsForward(argv, tc.ep, tc.name, tc.port) {
			t.Errorf("%+v %s %d: taken", tc.ep, tc.name, tc.port)
		}
	}
	if netdArgsForward([]string{"/usr/bin/vmchamp", "internal", "vsockd", "--container", "vmchamp-a"}, ep, "vmchamp-a", 40022) {
		t.Error("not a netd")
	}
}

// The kept EngineID: only from a private runtime dir, only an EngineID.
func TestEngineIDFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	ep := Endpoint{Host: "tcp://h:2376"}
	if got := cachedEngineID(ep); got != "" {
		t.Errorf("none kept: %q", got)
	}
	rememberEngineID(ep, "podman:h:/g")
	if got := cachedEngineID(ep); got != "podman:h:/g" {
		t.Errorf("kept %q", got)
	}
	if got := cachedEngineID(Endpoint{Host: "tcp://h:2377"}); got != "" {
		t.Errorf("another host's: %q", got)
	}
	writeTestFile(t, engineIDFile(ep), "tcp://h:2376\n")
	if got := cachedEngineID(ep); got != "" {
		t.Errorf("not an EngineID: %q", got)
	}
	rememberEngineID(ep, "docker:x")
	if err := os.Chmod(filepath.Join(dir, "vmchamp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := cachedEngineID(ep); got != "" {
		t.Errorf("from a dir others read: %q", got)
	}
}
