package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	docker "github.com/fsouza/go-dockerclient"
)

// Endpoint is the engine NewClient connects to, and where it came from.
type Endpoint struct {
	Host   string // unix:///…, tcp://…
	Source string // for messages: "$DOCKER_HOST", "docker context colima", …
	// Kind is the engine behind it (KindDocker, KindPodman) where it is
	// known (a project's settings record it), for hints; "": KindOf
	// guesses it from Host.
	Kind string
}

// NewClient connects to the host's container engine for building images:
// Docker or anything that speaks the Docker Engine API (Podman with
// `podman system service`, Colima, OrbStack, …). See ResolveEndpoint for
// which one, and UseEndpoint.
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

// UseEndpoint makes NewClient, and so the container backend, connect to ep
// instead of resolving one: a helper (vmchamp internal ssh-stdio, run by ssh from
// an editor with another environment) reaches the engine start used; a
// command for a project the engine its settings record. restore puts
// back what was before.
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

// endpointKey is the context key of WithEndpoint.
type endpointKey struct{}

// WithEndpoint is ctx in which NewClient and the container backend connect
// to ep, whatever the run's engine is: a machine listed on another
// engine (Machine.Engine).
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
		return nil, &downError{ep: ep, err: err}
	}
	return cli, nil
}

// ErrDefaultEngineDown is NewClient finding a default socket (no engine
// configured) that does not answer, e.g. /var/run/docker.sock of a
// Docker the user may not use (not in group docker). Unlike an engine
// the user named, it may count as no engine: builds go to the builder VM
// (see connect).
var ErrDefaultEngineDown = errors.New("the host's default engine does not answer")

// GroupHint is what to do about permission denied on the engine's socket.
const GroupHint = "add yourself to group docker (sudo usermod -aG docker $USER) and log in again, or use sg docker"

// downError is the engine at ep not answering the ping with err. It is
// ErrDefaultEngineDown too if ep is a default socket.
type downError struct {
	ep  Endpoint
	err error
}

func (e *downError) Error() string {
	return fmt.Sprintf("engine %s (%s) does not answer: %v", e.ep.Host, e.ep.Source, e.err)
}

// DownEndpoint is the endpoint that did not answer with err (NewClient's
// error), ok false if err is not that.
func DownEndpoint(err error) (ep Endpoint, ok bool) {
	var d *downError
	if errors.As(err, &d) {
		return d.ep, true
	}
	return Endpoint{}, false
}

func (e *downError) Unwrap() []error {
	if e.ep.Source == defaultSource {
		return []error{e.err, ErrDefaultEngineDown}
	}
	return []error{e.err}
}

// defaultSource is the Endpoint.Source of the default sockets.
const defaultSource = "default socket"

// PermissionDenied tells whether err is permission denied (EACCES), as on
// the socket of an engine the user may not use. The text counts too, in
// case a client does not wrap the error.
func PermissionDenied(err error) bool {
	return err != nil && (errors.Is(err, syscall.EACCES) || errors.Is(err, os.ErrPermission) ||
		strings.Contains(err.Error(), "permission denied"))
}

// DownReason is a short reason why NewClient failed with err, for
// messages: "permission denied", "connection refused", "no answer in
// time", else the error of the ping.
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
// (rootful, Docker Desktop, rootless), then Podman (rootless, rootful).
// "~" is $HOME, "$XDG_RUNTIME_DIR" that variable.
var defaultSockets = []string{
	"/var/run/docker.sock",
	"~/.docker/run/docker.sock",
	"$XDG_RUNTIME_DIR/docker.sock",
	"$XDG_RUNTIME_DIR/podman/podman.sock",
	"/run/podman/podman.sock",
}

// ErrNoEngine is ResolveEndpoint finding nothing to connect to.
var ErrNoEngine = errors.New("no container engine found: install Docker (or run Podman's `podman system service`), or point DOCKER_HOST at one")

// errTLSEngine is ResolveEndpoint finding an engine reached over TLS:
// one on another host (supported.go).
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
// That is the order of the Docker CLI, plus Podman's socket as
// fallback. An engine over TLS ($DOCKER_TLS_VERIFY, a context with
// client certificates) is refused: it is on another host.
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

// defaultSocketPaths are the paths of defaultSockets that exist, in order.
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

// currentContext is currentContext from the docker CLI config, "" if unset.
func currentContext(configDir string) string {
	b, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return ""
	}
	var c struct{ CurrentContext string }
	_ = json.Unmarshal(b, &c)
	return c.CurrentContext
}

// contextEndpoint reads the docker endpoint of context name from the CLI's
// context store: meta/<sha256 of name>/meta.json; one with TLS files
// (tls/<same>/docker/) is refused (errTLSEngine).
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
