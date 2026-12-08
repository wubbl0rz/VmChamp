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

// A container machine stays on the engine it was made on: its project's
// settings record the engine (settings engine, engine_host), every later
// command connects to that one (UseEndpoint), whatever DOCKER_HOST says
// then. With rootless Podman next to Docker either can hold a machine;
// vmchamp ls lists those of every engine it knows (KnownEndpoints).

// The kinds of engine a container machine can be on.
const (
	KindDocker = "docker"
	KindPodman = "podman"
)

// SettingsSource is the Endpoint.Source of the engine a project's
// settings record (RecordedEndpoint).
const SettingsSource = "the project's settings"

// otherEngineTimeout bounds each other engine DockerMachines asks; a var
// for tests.
var otherEngineTimeout = 3 * time.Second

// KindOf is ep's Kind, else the kind its socket's path names (podman or
// docker in it), "" if it names neither.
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

// userSocket tells whether host is a socket of the user's own (under
// $XDG_RUNTIME_DIR, /run/user/ or the home): a rootless engine's.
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

// PodmanSocketUnit is how a user gets rootless Podman's Docker API
// socket, $XDG_RUNTIME_DIR/podman/podman.sock.
const PodmanSocketUnit = "systemctl --user enable --now podman.socket"

// PermissionHint is what to do about permission denied on ep's socket,
// by the engine behind it: Docker's group; rootful Podman's socket is
// root's alone (no group helps), vmchamp takes rootless Podman instead.
func PermissionHint(ep Endpoint) string {
	switch KindOf(ep) {
	case KindPodman:
		if userSocket(ep.Host) {
			return "that Podman socket is not yours: use your own rootless Podman (" + PodmanSocketUnit + ")"
		}
		return "rootful Podman needs root: use rootless Podman instead (" + PodmanSocketUnit + "; vmchamp setup then offers it)"
	}
	// Docker, or another that speaks its API (Colima, OrbStack): its group.
	return GroupHint
}

// permissionHint is PermissionHint of the engine that refused with err
// (NewClient's), Docker's if it does not say.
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

// SameHost tells whether two endpoints' hosts are the same: unix
// sockets by their real paths (/var/run is /run).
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

// RecordedEndpoint is the engine a project's settings record: kind at
// host.
func RecordedEndpoint(kind, host string) Endpoint {
	return Endpoint{Host: host, Source: SettingsSource, Kind: kind}
}

// NamedConflict is the engine the user names ($DOCKER_HOST, a docker
// context) if it is another than rec, a
// project's recorded one; ok false if none is named or it is rec's.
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

// AddKnownEndpoints adds engines for DockerMachines to list the machines
// of: those the projects' settings record.
func AddKnownEndpoints(eps ...Endpoint) {
	knownMu.Lock()
	defer knownMu.Unlock()
	known = append(known, eps...)
}

// KnownEndpoints are the engines vmchamp knows on this host: the run's
// (UseEndpoint, else ResolveEndpoint), each default socket that is there,
// and those added (AddKnownEndpoints), each host once.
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

// engineList is the machines of one engine, by its EngineID.
type engineList struct {
	id string
	ms []Machine
}

// otherEngineMachines are vmchamp's containers on the known engines but
// the run's (KnownEndpoints), in their order: those that answer within
// otherEngineTimeout, asked all at once, so that one that hangs costs
// that timeout once. DockerMachines drops a daemon behind two sockets
// (the same id) but once.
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
	// EngineID's calls take no context: wait at most the timeout (and
	// a little), leaving one that hangs behind.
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

// Candidate is an engine that answers on this host, for a container
// machine (EngineCandidates, EngineChoices).
type Candidate struct {
	Endpoint
	Version  string // "podman 5.4.2"
	Rootless bool
	// Refused says why container machines cannot run on it
	// (engineRefusal), "" if they can: setup shows it, not to pick.
	Refused string
}

// String is the candidate for setup: "podman 5.4.2 (rootless) at
// unix://…".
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

// Caps are what the candidate is, as EngineCapsOf says it of the run's
// engine.
func (c Candidate) Caps() EngineCaps {
	return EngineCaps{Podman: c.Kind == KindPodman, Rootless: c.Rootless}
}

// EngineCandidates are the engines that answer for a new container
// machine and take it (engineRefusal): the one the user names ($DOCKER_HOST, a docker context) alone, else each default socket's, a daemon behind two
// sockets once. Each has its Kind. err is the named engine's, or the
// first default socket's if none answers.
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
			// Not offered (supported.go); said if nothing else answers.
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

// EngineChoices are the engines that answer on this host, for setup's
// engine row: the one the user names ($DOCKER_HOST, a docker context)
// first, then each default socket's, a daemon behind two sockets once;
// those container machines cannot run on with Refused (engineRefusal).
// An engine that does not answer is left out. It only asks them.
func EngineChoices(ctx context.Context) []Candidate {
	var eps []Endpoint
	if cur, err := ResolveEndpoint(os.Getenv, fileExists); err == nil && cur.Source != defaultSource {
		eps = append(eps, cur)
	}
	cs, _ := probeEngines(ctx, append(eps, defaultEndpoints()...))
	return cs
}

// defaultEndpoints are the default sockets that are there (defaultSockets).
func defaultEndpoints() []Endpoint {
	var eps []Endpoint
	for _, s := range defaultSocketPaths(os.Getenv, fileExists) {
		eps = append(eps, Endpoint{Host: "unix://" + s, Source: defaultSource})
	}
	return eps
}

// probeEngines asks each of eps what it is, at most otherEngineTimeout
// each: those that answer, a daemon behind two sockets once, each with
// its Kind and why container machines cannot run on it (Refused). first
// is the error of the first that does not answer.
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

// EngineKind is the kind of the engine at ep (KindDocker, KindPodman)
// as it says itself, else KindOf.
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
