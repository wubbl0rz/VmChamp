package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A container machine stays on the engine its settings record (UseEndpoint),
// whatever DOCKER_HOST says later; vmchamp ls lists all known engines.

// The kinds of engine a container machine can be on.
const (
	KindDocker = "docker"
	KindPodman = "podman"
)

// SettingsSource is the Endpoint.Source of RecordedEndpoint.
const SettingsSource = "the project's settings"

// otherEngineTimeout bounds each other engine DockerMachines asks; a var for tests.
var otherEngineTimeout = 3 * time.Second

// KindOf is ep's Kind, else guessed from the socket path, "" if unknown.
func KindOf(ep Endpoint) string {
	if ep.Kind != "" {
		return ep.Kind
	}
	switch h := strings.ToLower(ep.Host); {
	case strings.Contains(h, "podman"):
		return KindPodman
	case strings.Contains(h, "docker"):
		return KindDocker
	}
	return ""
}

// userSocket tells whether host is a user-owned (rootless engine's) socket.
func userSocket(host string) bool {
	p, ok := strings.CutPrefix(host, "unix://")
	if !ok {
		return false
	}
	for _, d := range []string{os.Getenv("XDG_RUNTIME_DIR"), "/run/user/", os.Getenv("HOME")} {
		if d != "" && strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}

// PodmanSocketUnit enables rootless Podman's Docker API socket.
const PodmanSocketUnit = "systemctl --user enable --now podman.socket"

// PermissionHint is what to do about permission denied on ep's socket.
// Rootful Podman's socket is root's alone (no group helps), hence rootless Podman.
func PermissionHint(ep Endpoint) string {
	switch KindOf(ep) {
	case KindPodman:
		if userSocket(ep.Host) {
			return "that Podman socket is not yours: use your own rootless Podman (" + PodmanSocketUnit + ")"
		}
		return "rootful Podman needs root: use rootless Podman instead (" + PodmanSocketUnit + "; vmchamp setup then offers it)"
	}
	return GroupHint
}

// permissionHint is PermissionHint of the engine behind NewClient's err, else Docker's.
func permissionHint(err error) string {
	if ep, ok := DownEndpoint(err); ok {
		return PermissionHint(ep)
	}
	return GroupHint
}

// StartHint is how to start the engine at ep that does not answer.
func StartHint(ep Endpoint) string {
	user := userSocket(ep.Host)
	switch {
	case KindOf(ep) == KindPodman && user:
		return "start it: " + PodmanSocketUnit + " (and loginctl enable-linger $USER, for it to run without a login session)"
	case KindOf(ep) == KindPodman:
		return "rootful Podman is not supported for container machines: use rootless Podman (" + PodmanSocketUnit + ")"
	case KindOf(ep) == KindDocker && user:
		return "start it: systemctl --user start docker"
	case KindOf(ep) == KindDocker:
		return "start it: sudo systemctl start docker"
	}
	return "start it"
}

// Describe names the engine at ep for messages: "podman at unix://…".
func Describe(ep Endpoint) string {
	if k := KindOf(ep); k != "" {
		return k + " at " + ep.Host
	}
	return ep.Host
}

// SameHost compares endpoint hosts, unix sockets by real path (/var/run is /run).
func SameHost(a, b string) bool {
	return normHost(a) == normHost(b)
}

func normHost(h string) string {
	p, ok := strings.CutPrefix(h, "unix://")
	if !ok {
		return h
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return "unix://" + filepath.Clean(p)
}

// RecordedEndpoint is the engine a project's settings record.
func RecordedEndpoint(kind, host string) Endpoint {
	return Endpoint{Host: host, Source: SettingsSource, Kind: kind}
}

// NamedConflict is the engine the user names ($DOCKER_HOST, docker context)
// if it differs from the recorded rec.
func NamedConflict(rec Endpoint) (named Endpoint, ok bool) {
	cur, err := ResolveEndpoint(os.Getenv, fileExists)
	if err != nil || cur.Source == defaultSource || SameHost(cur.Host, rec.Host) {
		return Endpoint{}, false
	}
	return cur, true
}

var (
	knownMu sync.Mutex
	known   []Endpoint
)

// AddKnownEndpoints adds the projects' recorded engines for DockerMachines.
func AddKnownEndpoints(eps ...Endpoint) {
	knownMu.Lock()
	defer knownMu.Unlock()
	known = append(known, eps...)
}

// KnownEndpoints are the run's engine, the present default sockets and the
// added ones, each host once, ssh:// left out.
func KnownEndpoints() []Endpoint {
	var eps []Endpoint
	if ep, err := hostEndpoint(); err == nil {
		eps = append(eps, ep)
	}
	for _, s := range defaultSocketPaths(os.Getenv, fileExists) {
		eps = append(eps, Endpoint{Host: "unix://" + s, Source: defaultSource})
	}
	knownMu.Lock()
	eps = append(eps, known...)
	knownMu.Unlock()
	var out []Endpoint
	for _, ep := range eps {
		dup := false
		for _, o := range out {
			dup = dup || SameHost(o.Host, ep.Host)
		}
		if !dup && !strings.HasPrefix(ep.Host, "ssh://") {
			out = append(out, ep)
		}
	}
	return out
}

type engineList struct {
	id string
	ms []Machine
}

// otherEngineMachines lists machines on the known engines other than the
// run's, asked in parallel so a hanging one costs otherEngineTimeout once.
// DockerMachines dedups a daemon behind two sockets by id.
func otherEngineMachines(ctx context.Context) []engineList {
	cur, curErr := endpointFor(ctx)
	var eps []Endpoint
	for _, ep := range KnownEndpoints() {
		if curErr == nil && SameHost(cur.Host, ep.Host) {
			continue
		}
		eps = append(eps, ep)
	}
	if len(eps) == 0 {
		return nil
	}
	var mu sync.Mutex
	got := make([]*engineList, len(eps))
	var wg sync.WaitGroup
	for i, ep := range eps {
		wg.Go(func() {
			ectx, cancel := context.WithTimeout(WithEndpoint(ctx, ep), otherEngineTimeout)
			defer cancel()
			cli, err := dockerClient(ectx)
			if err != nil {
				return
			}
			id, err := EngineID(cli)
			if err != nil {
				return
			}
			ms, err := dockerMachinesOn(ectx)
			if err != nil {
				return
			}
			mu.Lock()
			got[i] = &engineList{id: id, ms: ms}
			mu.Unlock()
		})
	}
	// EngineID takes no context: stop waiting after the timeout, leaving a hung one behind.
	all := make(chan struct{})
	go func() { wg.Wait(); close(all) }()
	select {
	case <-all:
	case <-time.After(otherEngineTimeout + 200*time.Millisecond):
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	var out []engineList
	for _, l := range got {
		if l != nil {
			out = append(out, *l)
		}
	}
	return out
}

// Candidate is an engine that answers on this host.
type Candidate struct {
	Endpoint
	Version  string // "podman 5.4.2"
	Rootless bool
	// Refused: why container machines cannot run on it; setup shows it but not as a choice.
	Refused string
}

// String is "podman 5.4.2 (rootless) at unix://…".
func (c Candidate) String() string {
	return c.Name() + " at " + c.Host
}

// Name is the candidate without its address: "podman 5.4.2 (rootless)".
func (c Candidate) Name() string {
	s := c.Version
	if s == "" {
		s = cmp.Or(KindOf(c.Endpoint), "engine")
	}
	if c.Rootless {
		s += " (rootless)"
	}
	return s
}

// Caps are the candidate's EngineCaps.
func (c Candidate) Caps() EngineCaps {
	return EngineCaps{Podman: c.Kind == KindPodman, Rootless: c.Rootless}
}

// EngineCandidates are the usable engines for a new container machine: the
// named one alone, else each default socket's. err is the named engine's or
// the first error if none is usable.
func EngineCandidates(ctx context.Context) ([]Candidate, error) {
	cur, err := ResolveEndpoint(os.Getenv, fileExists)
	if err != nil {
		return nil, err
	}
	eps := []Endpoint{cur}
	if cur.Source == defaultSource {
		eps = defaultEndpoints()
	}
	all, first := probeEngines(ctx, eps)
	var cs []Candidate
	var refused error
	for _, c := range all {
		if c.Refused != "" {
			// Reported only if nothing else answers.
			if refused == nil {
				refused = fmt.Errorf("engine %s: %s", c.Host, c.Refused)
			}
			continue
		}
		cs = append(cs, c)
	}
	switch {
	case len(cs) > 0:
		first = nil
	case refused != nil:
		first = refused
	}
	return cs, first
}

// EngineChoices are the answering engines for setup's engine row: the named
// one first, then the default sockets', refused ones marked.
func EngineChoices(ctx context.Context) []Candidate {
	var eps []Endpoint
	if cur, err := ResolveEndpoint(os.Getenv, fileExists); err == nil && cur.Source != defaultSource {
		eps = append(eps, cur)
	}
	cs, _ := probeEngines(ctx, append(eps, defaultEndpoints()...))
	return cs
}

// defaultEndpoints are the default sockets that exist.
func defaultEndpoints() []Endpoint {
	var eps []Endpoint
	for _, s := range defaultSocketPaths(os.Getenv, fileExists) {
		eps = append(eps, Endpoint{Host: "unix://" + s, Source: defaultSource})
	}
	return eps
}

// probeEngines asks each of eps (otherEngineTimeout each) for its kind and
// refusal, one per daemon; first is the first non-answer's error.
func probeEngines(ctx context.Context, eps []Endpoint) (cs []Candidate, first error) {
	seen := map[string]bool{}
	for _, ep := range eps {
		ectx, cancel := context.WithTimeout(ctx, otherEngineTimeout)
		cli, err := NewClientAt(ectx, ep)
		if err != nil {
			cancel()
			if first == nil {
				first = err
			}
			continue
		}
		k, kerr := kindOf(cli)
		id, iderr := EngineID(cli)
		version := EngineVersion(ectx, cli)
		cancel()
		if kerr != nil || iderr != nil || seen[id] {
			continue
		}
		seen[id] = true
		ep.Kind = KindDocker
		if k.podman {
			ep.Kind = KindPodman
		}
		c := Candidate{Endpoint: ep, Version: version, Rootless: k.rootless}
		if err := engineRefusal(k); err != nil {
			c.Refused = err.Error()
		}
		cs = append(cs, c)
	}
	return cs, first
}

// EngineKind is the kind the engine at ep reports, else KindOf.
func EngineKind(ctx context.Context, ep Endpoint) string {
	ctx, cancel := context.WithTimeout(ctx, otherEngineTimeout)
	defer cancel()
	cli, err := NewClientAt(ctx, ep)
	if err != nil {
		return KindOf(ep)
	}
	if k, err := kindOf(cli); err == nil {
		if k.podman {
			return KindPodman
		}
		return KindDocker
	}
	return KindOf(ep)
}
