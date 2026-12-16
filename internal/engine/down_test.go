package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// deniedSocket is a Unix socket that listens but that the user may not
// connect to (mode 000), as /var/run/docker.sock outside group docker.
func deniedSocket(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root connects to any socket")
	}
	sock := filepath.Join(sockDir(t), "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := os.Chmod(sock, 0); err != nil {
		t.Fatal(err)
	}
	return sock
}

// refusedSocket is a socket file nothing listens on.
func refusedSocket(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(sockDir(t), "r.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	return sock
}

func TestPermissionDenied(t *testing.T) {
	sock := deniedSocket(t)
	_, err := net.Dial("unix", sock)
	if err == nil || !PermissionDenied(err) {
		t.Errorf("dial a socket of mode 000: %v", err)
	}
	if !PermissionDenied(fmt.Errorf("wrapped: %w", err)) {
		t.Error("wrapped: not denied")
	}
	if !PermissionDenied(errors.New("Get http://x: dial unix /s: connect: permission denied")) {
		t.Error("text only: not denied")
	}
	_, err = net.Dial("unix", refusedSocket(t))
	if err == nil || PermissionDenied(err) {
		t.Errorf("refused: %v", err)
	}
	if PermissionDenied(nil) {
		t.Error("nil is denied")
	}
}

// noConfig clears what ResolveEndpoint reads before the default sockets, and sets those
// to socks.
func noConfig(t *testing.T, socks ...string) {
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	old := defaultSockets
	defaultSockets = socks
	t.Cleanup(func() { defaultSockets = old })
}

func TestNewClientDown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	denied := deniedSocket(t)
	noConfig(t, denied)
	_, err := NewClient(ctx)
	if !errors.Is(err, ErrDefaultEngineDown) || !PermissionDenied(err) || DownReason(err) != "permission denied" {
		t.Errorf("default socket, denied: %v (%q)", err, DownReason(err))
	}
	if !strings.Contains(err.Error(), "unix://"+denied+" (default socket) does not answer") {
		t.Errorf("message: %v", err)
	}

	noConfig(t, refusedSocket(t))
	_, err = NewClient(ctx)
	if !errors.Is(err, ErrDefaultEngineDown) || PermissionDenied(err) || DownReason(err) != "connection refused" {
		t.Errorf("default socket, refused: %v (%q)", err, DownReason(err))
	}

	// Named: not the default's.
	noConfig(t)
	t.Setenv("DOCKER_HOST", "unix://"+denied)
	_, err = NewClient(ctx)
	if err == nil || errors.Is(err, ErrDefaultEngineDown) || !PermissionDenied(err) {
		t.Errorf("DOCKER_HOST, denied: %v", err)
	}

	// Named, but its socket is not there. On Linux still the user's to
	// fix: an error, no builder VM (review R2).
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "docker.sock"))
	onHost(t, "linux")
	_, err = NewClient(ctx)
	if err == nil || errors.Is(err, ErrDefaultEngineDown) {
		t.Errorf("linux, DOCKER_HOST, no socket: %v", err)
	}
	if use, uerr := useBuilder(err, true); use || uerr == nil {
		t.Errorf("linux, DOCKER_HOST, no socket: builder %v, %v", use, uerr)
	}
	// On a Mac (Docker Desktop quit, its context still the current one): no
	// engine, so vm bases build in the builder.
	onHost(t, "darwin")
	_, err = NewClient(ctx)
	if !errors.Is(err, ErrDefaultEngineDown) {
		t.Errorf("mac, DOCKER_HOST, no socket: %v", err)
	}
	if use, uerr := useBuilder(err, true); !use || uerr != nil {
		t.Errorf("mac, DOCKER_HOST, no socket: builder %v, %v", use, uerr)
	}
}

func TestUseBuilder(t *testing.T) {
	linuxTexts(t)
	denied := &downError{ep: Endpoint{Host: "unix:///d", Source: defaultSource}, err: errors.New("connect: permission denied")}
	refused := &downError{ep: Endpoint{Host: "unix:///d", Source: defaultSource}, err: errors.New("cannot connect")}
	named := &downError{ep: Endpoint{Host: "unix:///d", Source: "$DOCKER_HOST"}, err: errors.New("connect: permission denied")}
	other := errors.New("docker context x has no docker endpoint")
	for _, c := range []struct {
		name    string
		err     error
		canVM   bool
		builder bool
		want    error  // errors.Is the returned error, if not nil
		text    string // in the returned error
	}{
		{"no engine, vm", ErrNoEngine, true, true, nil, ""},
		{"no engine, no vm", ErrNoEngine, false, false, ErrNoMachines, ""},
		{"default denied, vm", denied, true, true, nil, ""},
		{"default refused, vm", refused, true, true, nil, ""},
		{"default denied, no vm", denied, false, false, denied, "usermod -aG docker"},
		{"default refused, no vm", refused, false, false, refused, "cannot connect"},
		{"named denied, vm", named, true, false, named, "$DOCKER_HOST"},
		{"context broken, vm", other, true, false, other, ""},
	} {
		builder, err := useBuilder(c.err, c.canVM)
		switch {
		case builder != c.builder:
			t.Errorf("%s: builder %v", c.name, builder)
		case c.want == nil && err != nil, c.want != nil && !errors.Is(err, c.want):
			t.Errorf("%s: error %v, want %v", c.name, err, c.want)
		case c.text != "" && !strings.Contains(err.Error(), c.text):
			t.Errorf("%s: %v lacks %q", c.name, err, c.text)
		}
	}
}

func TestConnectError(t *testing.T) {
	linuxTexts(t)
	denied := &downError{ep: Endpoint{Host: "unix:///d", Source: defaultSource}, err: errors.New("connect: permission denied")}
	other := errors.New("docker context x has no docker endpoint")
	for _, c := range []struct {
		name  string
		err   error
		canVM bool
		want  error  // errors.Is the returned error
		text  string // in the returned error
	}{
		{"no engine, no vm", ErrNoEngine, false, ErrNoMachines, NoVMs},
		{"no engine, vm", ErrNoEngine, true, ErrNoEngine, ""},
		{"denied", denied, false, denied, "usermod -aG docker"},
		{"other", other, false, other, ""},
	} {
		if err := connectError(c.err, c.canVM); !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: %v, want %v (%q)", c.name, err, c.want, c.text)
		}
	}
	// What takes no engine as no machines (DockerMachines) still does.
	if err := connectError(ErrNoEngine, false); !errors.Is(err, ErrNoEngine) || err.Error() != ErrNoMachines.Error() {
		t.Errorf("no engine, no vm: %v", err)
	}
}
