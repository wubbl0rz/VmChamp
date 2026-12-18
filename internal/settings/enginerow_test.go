package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

var (
	testDocker  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"}
	testPodman  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Rootless: true}
	noPodman    = engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindPodman}, Missing: "not installed", Hint: "podman is not installed: install it, then run vmchamp setup again"}
	noDocker    = engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running", Hint: "docker is not running"}
	namedPodman = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///tmp/p.sock", Kind: engine.KindPodman, Source: "$DOCKER_HOST"}, Version: "podman 5.4.2", Rootless: true}
)

// engineHost is a container host with engines, s on engine at host.
func engineHost(host string, engines ...engine.Candidate) (*Settings, Host) {
	h := Host{CPUs: 4, MemMiB: 8192, Engine: true, Engines: engines}
	s := Proposal(Defaults(h), h)
	s.Backend = engine.BackendContainer
	s.fixNetwork(false)
	if host != "" {
		s.EngineHost = host
		for _, c := range engines {
			if c.Host == host {
				s.Engine = c.Kind
			}
		}
	}
	return &s, h
}

// The engine row: shows the recorded engine; ←→ through docker's and
// podman's (stopping at the ends). A kind without an engine for machines
// can be picked but is grey (Unusable: why and what to do), recorded as
// its kind without a host. Hidden for a vm.
func TestEngineRow(t *testing.T) {
	unusable := func(r ui.Row) string {
		if r.Unusable == nil {
			return ""
		}
		return r.Unusable()
	}
	// Docker; Podman not installed.
	s, h := engineHost(testDocker.Host, testDocker, noPodman)
	r := rowNamed(Rows(s, h), "engine")
	if r.Label != "engine" || r.Hidden() || r.Sub != nil {
		t.Fatalf("no engine row: %+v", r)
	}
	if v, n := r.Value(), r.Note(); v != "docker 29.1.0" || n != "at unix:///var/run/docker.sock · podman not installed" || unusable(r) != "" {
		t.Errorf("one engine: %q · %q", v, n)
	}
	r.Move(1)
	if v, n := r.Value(), r.Note(); v != "podman" || n != "not installed" || unusable(r) != noPodman.Hint || s.Engine != engine.KindPodman || s.EngineHost != "" {
		t.Errorf("→ podman: %q · %q · %q, %s %q", v, n, unusable(r), s.Engine, s.EngineHost)
	}
	r.Move(1) // stops at the last
	r.Move(-1)
	if s.EngineHost != testDocker.Host || s.Engine != engine.KindDocker || unusable(r) != "" {
		t.Errorf("← docker: %s %s", s.Engine, s.EngineHost)
	}

	// Two, the recorded one (podman, second) picked.
	s, h = engineHost(testPodman.Host, testDocker, testPodman)
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "podman 5.4.2 (rootless)" || n != "at unix:///run/user/1000/podman/podman.sock" {
		t.Errorf("recorded: %q · %q", v, n)
	}
	r.Move(-1)
	if s.EngineHost != testDocker.Host || s.Engine != engine.KindDocker || r.Value() != "docker 29.1.0" {
		t.Errorf("←: %s %s %q", s.Engine, s.EngineHost, r.Value())
	}
	r.Move(-1) // stops at the first
	if s.EngineHost != testDocker.Host {
		t.Errorf("← at the first: %s", s.EngineHost)
	}
	r.Move(1)
	if s.EngineHost != testPodman.Host {
		t.Errorf("→: %s", s.EngineHost)
	}

	// The named one says so; Docker not running.
	s, h = engineHost(namedPodman.Host, noDocker, namedPodman, testPodman)
	r = rowNamed(Rows(s, h), "engine")
	if n := r.Note(); n != "at unix:///tmp/p.sock ($DOCKER_HOST) · docker not running" {
		t.Errorf("named: %q", n)
	}
	r.Move(1)
	if s.EngineHost != testPodman.Host {
		t.Errorf("→ from the named one: %s", s.EngineHost)
	}

	// The recorded engine does not answer: still picked and saved, with
	// its kind's why; another can be picked.
	s, h = engineHost("", testDocker, noPodman)
	s.Engine, s.EngineHost = engine.KindPodman, "unix:///run/user/1000/podman/podman.sock"
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "podman" || n != "at unix:///run/user/1000/podman/podman.sock, not installed" || unusable(r) != "" {
		t.Errorf("down: %q · %q", v, n)
	}
	r.Move(-1)
	if s.EngineHost != testDocker.Host {
		t.Errorf("← from the down one: %s", s.EngineHost)
	}

	// No engine: none, saved so (start says why); both kinds grey.
	s, h = engineHost("", noDocker, noPodman)
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "none" || n != "no engine for container machines answers here · docker not running · podman not installed" || unusable(r) != "" {
		t.Errorf("none: %q · %q", v, n)
	}
	r.Move(1)
	if r.Value() != "docker" || unusable(r) != noDocker.Hint {
		t.Errorf("→ docker: %q %q", r.Value(), unusable(r))
	}

	// A vm: hidden.
	s.Backend = engine.BackendVM
	if !rowNamed(Rows(s, h), "engine").Hidden() {
		t.Error("vm: engine row shown")
	}
}

// The engine picked decides what fits: on rootless Podman, a feature for
// rootless containers in the machine does not (NestedContainersMisfit),
// on Docker it does; and the sudo row's note warns of root on the host
// on Docker only.
func TestEngineRowCaps(t *testing.T) {
	if engine.OnMac() {
		t.Skip("no host root through a Mac engine: no rootful note")
	}
	s, h := engineHost(testDocker.Host, testDocker, testPodman)
	if got := sudoNote(s, h); !strings.Contains(got, "root on /work") {
		t.Errorf("docker: %q", got)
	}
	s.EngineHost = testPodman.Host
	if got := h.onEngineOf(s).EngineCaps; !got.RootlessPodman() {
		t.Errorf("podman: %+v", got)
	}
	if got := sudoNote(s, h); strings.Contains(got, "root on /work") {
		t.Errorf("podman sudo note: %q", got)
	}
}

// Several stopped engines of one kind (apps on a Mac): each its own grey
// option, named by its label, and ←→ goes through all of them.
func TestEngineRowStoppedApps(t *testing.T) {
	colima := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running", Label: "Colima", Hint: "Colima is not running"}
	desktop := engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running", Label: "Docker Desktop", Hint: "Docker Desktop is not running"}
	s, h := engineHost(testDocker.Host, testDocker, colima, desktop, noPodman)
	r := rowNamed(Rows(s, h), "engine")
	if n := r.Note(); n != "at unix:///var/run/docker.sock · Colima not running · Docker Desktop not running · podman not installed" {
		t.Errorf("note: %q", n)
	}
	want := []struct{ value, unusable string }{
		{"Colima", colima.Hint}, {"Docker Desktop", desktop.Hint}, {"podman", noPodman.Hint},
	}
	for _, w := range want {
		r.Move(1)
		if v, u := r.Value(), r.Unusable(); v != w.value || u != w.unusable || s.EngineHost != "" {
			t.Errorf("→ %s: %q %q %q", w.value, v, u, s.EngineHost)
		}
	}
	if _, last := r.Ends(); !last {
		t.Error("not at the end")
	}
	for i := len(want) - 2; i >= 0; i-- {
		r.Move(-1)
		if v := r.Value(); v != want[i].value {
			t.Errorf("← %s: %q", want[i].value, v)
		}
	}
	r.Move(-1)
	if r.Value() != "docker 29.1.0" || s.EngineHost != testDocker.Host {
		t.Errorf("← docker: %q %q", r.Value(), s.EngineHost)
	}
}
