package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	docker "github.com/fsouza/go-dockerclient"
)

// Endpoint is the engine NewClient connects to and where that came from.
type Endpoint struct {
	Host   string // unix:///…, tcp://…
	Source string // for messages: "$DOCKER_HOST", "docker context colima", …
	// Kind is KindDocker or KindPodman where known (from settings), for hints.
	Kind string
}

// Named tells whether the user named ep ($DOCKER_HOST, a docker context),
// not vmchamp (a default socket, the settings).
func (ep Endpoint) Named() bool {
	return ep.Source != "" && ep.Source != defaultSource && ep.Source != SettingsSource
}

// NewClient connects to the host's Docker-API engine (Docker, Podman,
// Colima, …), chosen by ResolveEndpoint unless UseEndpoint pinned one.
func NewClient(ctx context.Context) (*docker.Client, error) {
	ep, err := endpointFor(ctx)
	if err != nil {
		return nil, err
	}
	return NewClientAt(ctx, ep)
}

var (
	pinnedMu sync.Mutex
	pinned   *Endpoint
)

// UseEndpoint pins NewClient to ep, e.g. the engine a project's settings
// record, since helpers like ssh-stdio run in an editor's environment.
func UseEndpoint(ep Endpoint) (restore func()) {
	pinnedMu.Lock()
	defer pinnedMu.Unlock()
	old := pinned
	pinned = &ep
	return func() {
		pinnedMu.Lock()
		defer pinnedMu.Unlock()
		pinned = old
	}
}

type endpointKey struct{}

// WithEndpoint makes NewClient use ep under ctx, for a machine on another engine.
func WithEndpoint(ctx context.Context, ep Endpoint) context.Context {
	return context.WithValue(ctx, endpointKey{}, ep)
}

// endpointFor is ctx's endpoint (WithEndpoint), else hostEndpoint.
func endpointFor(ctx context.Context) (Endpoint, error) {
	if ep, ok := ctx.Value(endpointKey{}).(Endpoint); ok {
		return ep, nil
	}
	return hostEndpoint()
}

// hostEndpoint is UseEndpoint's endpoint, else ResolveEndpoint's.
func hostEndpoint() (Endpoint, error) {
	pinnedMu.Lock()
	defer pinnedMu.Unlock()
	if pinned != nil {
		return *pinned, nil
	}
	return ResolveEndpoint(os.Getenv, fileExists)
}

// NewClientAt connects to the engine at ep and makes sure it answers.
func NewClientAt(ctx context.Context, ep Endpoint) (*docker.Client, error) {
	if strings.HasPrefix(ep.Host, "ssh://") {
		return nil, fmt.Errorf("engine %s (%s): ssh endpoints are not supported", ep.Host, ep.Source)
	}
	cli, err := docker.NewClient(ep.Host)
	if err != nil {
		return nil, fmt.Errorf("engine %s (%s): %w", ep.Host, ep.Source, err)
	}
	if err := cli.PingWithContext(ctx); err != nil {
		return nil, &downError{ep: ep, err: err, gone: ep.Named() && socketGone(ep.Host)}
	}
	return cli, nil
}

// ErrDefaultEngineDown: an unconfigured default socket does not answer (e.g.
// not in group docker), or a named engine's socket is not there at all
// (Docker Desktop quit: its context stays the current one). Unlike a named
// engine that is there but fails, it may count as none, so builds go to the
// builder VM (useBuilder).
var ErrDefaultEngineDown = errors.New("the host's default engine does not answer")

// GroupHint is what to do about permission denied on the engine's socket.
const GroupHint = "add yourself to group docker (sudo usermod -aG docker $USER) and log in again, or use sg docker"

// downError is a failed ping of ep; it also matches ErrDefaultEngineDown for
// a default socket, and for a named one whose socket file is gone.
type downError struct {
	ep   Endpoint
	err  error
	gone bool
}

func (e *downError) Error() string {
	return fmt.Sprintf("engine %s (%s) does not answer: %v", e.ep.Host, e.ep.Source, e.err)
}

// socketGone tells whether host is a unix socket whose file is not there:
// its engine is not running, rather than failing.
func socketGone(host string) bool {
	path, ok := strings.CutPrefix(host, "unix://")
	if !ok {
		return false
	}
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// DownEndpoint is the endpoint of NewClient's downError err.
func DownEndpoint(err error) (ep Endpoint, ok bool) {
	var d *downError
	if errors.As(err, &d) {
		return d.ep, true
	}
	return Endpoint{}, false
}

func (e *downError) Unwrap() []error {
	if e.ep.Source == defaultSource || e.gone {
		return []error{e.err, ErrDefaultEngineDown}
	}
	return []error{e.err}
}

// defaultSource is the Endpoint.Source of the default sockets.
const defaultSource = "default socket"

// PermissionDenied tells whether err is EACCES; the text is checked too, as
// clients do not always wrap the error.
func PermissionDenied(err error) bool {
	return err != nil && (errors.Is(err, syscall.EACCES) || errors.Is(err, os.ErrPermission) ||
		strings.Contains(err.Error(), "permission denied"))
}

// DownReason is a short reason why NewClient failed with err, for messages.
func DownReason(err error) string {
	switch {
	case PermissionDenied(err):
		return "permission denied"
	case errors.Is(err, docker.ErrConnectionRefused) || errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer in time"
	}
	var d *downError
	if errors.As(err, &d) {
		return strings.Join(strings.Fields(d.err.Error()), " ")
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

// defaultSockets are tried in order when nothing is configured: Docker
// (rootful, Desktop, rootless), then Podman (rootless, rootful).
var defaultSockets = []string{
	"/var/run/docker.sock",
	"~/.docker/run/docker.sock",
	"$XDG_RUNTIME_DIR/docker.sock",
	"$XDG_RUNTIME_DIR/podman/podman.sock",
	"/run/podman/podman.sock",
}

var ErrNoEngine = errors.New("no container engine found: install Docker (or run Podman's `podman system service`), or point DOCKER_HOST at one")

// errTLSEngine refuses a TLS engine: it is on another host (supported.go).
func errTLSEngine(src string) error {
	return fmt.Errorf("%s reaches its engine over TLS, so on another host: vmchamp uses Docker or rootless Podman on this host", src)
}

// ResolveEndpoint picks the engine, first match wins:
//
//  1. $DOCKER_HOST
//  2. the docker context ($DOCKER_CONTEXT, else currentContext in
//     $DOCKER_CONFIG/config.json), unless it is "default"
//  3. the first of defaultSockets that exists
//
// That is the Docker CLI's order plus Podman's sockets. A TLS engine is
// refused: it is on another host.
func ResolveEndpoint(getenv func(string) string, exists func(string) bool) (Endpoint, error) {
	if h := getenv("DOCKER_HOST"); h != "" {
		if v := getenv("DOCKER_TLS_VERIFY"); v != "" && v != "0" {
			return Endpoint{}, errTLSEngine("$DOCKER_HOST with $DOCKER_TLS_VERIFY")
		}
		return Endpoint{Host: h, Source: "$DOCKER_HOST"}, nil
	}
	configDir := getenv("DOCKER_CONFIG")
	if configDir == "" {
		configDir = expandHome("~/.docker", getenv)
	}
	name := getenv("DOCKER_CONTEXT")
	if name == "" {
		name = currentContext(configDir)
	}
	if name != "" && name != "default" {
		return contextEndpoint(configDir, name, exists)
	}
	if ss := defaultSocketPaths(getenv, exists); len(ss) > 0 {
		return Endpoint{Host: "unix://" + ss[0], Source: defaultSource}, nil
	}
	return Endpoint{}, ErrNoEngine
}

func defaultSocketPaths(getenv func(string) string, exists func(string) bool) []string {
	var ss []string
	for _, s := range defaultSockets {
		if strings.HasPrefix(s, "$XDG_RUNTIME_DIR/") {
			xdg := getenv("XDG_RUNTIME_DIR")
			if xdg == "" {
				continue
			}
			s = xdg + strings.TrimPrefix(s, "$XDG_RUNTIME_DIR")
		}
		s = expandHome(s, getenv)
		if exists(s) {
			ss = append(ss, s)
		}
	}
	return ss
}

func currentContext(configDir string) string {
	b, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return ""
	}
	var c struct{ CurrentContext string }
	_ = json.Unmarshal(b, &c)
	return c.CurrentContext
}

// contextEndpoint reads context name from the CLI's store
// (meta/<sha256>/meta.json); one with TLS files is refused.
func contextEndpoint(configDir, name string, exists func(string) bool) (Endpoint, error) {
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	src := "docker context " + name
	b, err := os.ReadFile(filepath.Join(configDir, "contexts", "meta", id, "meta.json"))
	if err != nil {
		return Endpoint{}, fmt.Errorf("%s: %w", src, err)
	}
	var meta struct {
		Endpoints map[string]struct{ Host string }
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return Endpoint{}, fmt.Errorf("%s: %w", src, err)
	}
	host := meta.Endpoints["docker"].Host
	if host == "" {
		return Endpoint{}, fmt.Errorf("%s has no docker endpoint", src)
	}
	if tls := filepath.Join(configDir, "contexts", "tls", id, "docker"); exists(filepath.Join(tls, "cert.pem")) || exists(filepath.Join(tls, "ca.pem")) {
		return Endpoint{}, errTLSEngine(src)
	}
	return Endpoint{Host: host, Source: src}, nil
}

func expandHome(p string, getenv func(string) string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(getenv("HOME"), rest)
	}
	return p
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
