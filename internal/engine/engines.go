package engine

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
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
const SettingsSource = "the project settings"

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
	if OnMac() {
		return macPermissionHint
	}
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
	if OnMac() {
		return macStartHint(ep)
	}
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

// UserEndpoint is the engine the user's environment names (ResolveEndpoint),
// whatever a project records.
func UserEndpoint() (Endpoint, error) { return ResolveEndpoint(os.Getenv, fileExists) }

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

// Candidate is an engine that answers on this host, or (Missing) a kind
// of engine none of which can take a container machine here.
type Candidate struct {
	Endpoint
	Version  string // "podman 5.4.2"
	Rootless bool
	// Refused: why container machines cannot run on it.
	Refused string
	// Missing: no engine of Kind that takes container machines answers
	// here; says why in a few words ("not installed"). Host is "".
	Missing string
	// Label names a Missing one other than by its kind: an app of
	// several of one kind that is installed but not running ("Colima"
	// on a Mac). "" is its kind.
	Label string
	// Hint is Missing at length: "podman is not running". A stopped
	// engine names no start command (setup shows only that it is off).
	Hint string
	// short is Refused in a few words, for Missing.
	short string
}

// Usable tells whether a container machine can be made on c.
func (c Candidate) Usable() bool { return c.Refused == "" && c.Missing == "" }

// String is "podman 5.4.2 (rootless) at unix://…".
func (c Candidate) String() string {
	return c.Name() + " at " + c.Host
}

// Name is the candidate without its address: "podman 5.4.2 (rootless)".
func (c Candidate) Name() string {
	if c.Missing != "" && c.Label != "" {
		return c.Label
	}
	s := c.Version
	if s == "" {
		s = cmp.Or(KindOf(c.Endpoint), "engine")
	}
	if c.Rootless {
		s += " (rootless)"
	}
	if p := Product(c.Host); p != "" {
		s += " in " + p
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
	all, fails := probeEngines(ctx, eps)
	var first error
	if len(fails) > 0 {
		first = fails[0].err
	}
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

// EngineChoices are setup's engine choices: always Docker's, then
// Podman's. Each kind is its answering usable engines (a named one, as
// $DOCKER_HOST's, first, then the default sockets' other daemons), or
// one Missing candidate that says why there is none. Refused
// engines (one in a VM of its own, rootful Podman, …) are left out; with
// no other of their kind, the Missing one says so.
func EngineChoices(ctx context.Context) []Candidate {
	var eps []Endpoint
	if cur, err := ResolveEndpoint(os.Getenv, fileExists); err == nil && cur.Source != defaultSource {
		eps = append(eps, cur)
	}
	cs, fails := probeEngines(ctx, append(eps, defaultEndpoints()...))
	return engineChoices(cs, fails, lookPath)
}

// lookPath is exec.LookPath; a var for tests.
var lookPath = exec.LookPath

func engineChoices(cs []Candidate, fails []probeFail, look func(string) (string, error)) []Candidate {
	var out []Candidate
	for _, kind := range []string{KindDocker, KindPodman} {
		n := len(out)
		for _, c := range cs {
			if c.Kind == kind && c.Usable() {
				out = append(out, c)
			}
		}
		if kind == KindDocker && OnMac() {
			out = append(out, macStopped(out[n:], fails, look)...)
		}
		if len(out) == n {
			if kind == KindPodman && OnMac() {
				// Podman on a Mac is not one vmchamp names (yet).
				continue
			}
			why, hint := missingWhy(kind, cs, fails, look)
			out = append(out, Candidate{Endpoint: Endpoint{Kind: kind}, Missing: why, Hint: hint})
		}
	}
	return out
}

// missingWhy says in a word or three why no engine of kind takes container
// machines here, and at length with what to do (hint): a refused one
// answers, one does not answer (no access, not running), the program is
// there without a socket, or it is not installed.
func missingWhy(kind string, cs []Candidate, fails []probeFail, look func(string) (string, error)) (why, hint string) {
	for _, c := range cs {
		if c.Kind == kind && c.Refused != "" {
			return c.short, c.Refused
		}
	}
	var down *probeFail
	for i, f := range fails {
		// Prefer the socket an engine for machines would be at.
		if KindOf(f.ep) == kind && (down == nil || machineSocket(f.ep) && !machineSocket(down.ep)) {
			down = &fails[i]
		}
	}
	if OnMac() {
		return macMissing(down)
	}
	switch {
	case down != nil && PermissionDenied(down.err):
		return "no access", "no access to " + strings.TrimPrefix(down.ep.Host, "unix://") + ": " + PermissionHint(down.ep)
	case down != nil:
		return "not running", kind + " is not running"
	}
	if _, err := look(kind); err == nil {
		return "not running", kind + " is not running"
	}
	return "not installed", kind + " is not installed: install it, then run vmchamp setup again"
}

// machineSocket tells whether ep is where an engine for container machines
// would be: rootful Docker's or the user's own Podman's.
func machineSocket(ep Endpoint) bool {
	return userSocket(ep.Host) == (KindOf(ep) == KindPodman)
}

// refusalShort is engineRefusal(k) in a few words, "" if none.
func refusalShort(k engineKind) string {
	switch {
	case k.rootless && !k.podman:
		return "rootless only"
	case k.usernsRemap && !k.podman:
		return "userns-remap"
	case k.podman && !k.rootless:
		return "rootful only"
	case k.elsewhere != "" && k.otherKernel:
		return "in its own VM"
	case k.cgroup1:
		return "no cgroup v2"
	}
	return ""
}

// defaultEndpoints are the default sockets that exist.
func defaultEndpoints() []Endpoint {
	var eps []Endpoint
	for _, s := range defaultSocketPaths(os.Getenv, fileExists) {
		eps = append(eps, Endpoint{Host: "unix://" + s, Source: defaultSource})
	}
	return eps
}

// probeFail is an endpoint that does not answer, with why.
type probeFail struct {
	ep  Endpoint
	err error
}

// probeEngines asks each of eps (otherEngineTimeout each) for its kind and
// refusal, one per daemon; fails are those that do not answer, in order.
func probeEngines(ctx context.Context, eps []Endpoint) (cs []Candidate, fails []probeFail) {
	seen := map[string]bool{}
	for _, ep := range eps {
		ectx, cancel := context.WithTimeout(ctx, otherEngineTimeout)
		cli, err := NewClientAt(ectx, ep)
		if err != nil {
			cancel()
			fails = append(fails, probeFail{ep: ep, err: err})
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
			c.Refused, c.short = err.Error(), refusalShort(k)
		}
		cs = append(cs, c)
	}
	return cs, fails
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
