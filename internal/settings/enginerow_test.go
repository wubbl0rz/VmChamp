package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

var (
	testDocker  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"}
	testPodman  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Rootless: true}
	noPodman    = engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindPodman}, Missing: "not installed"}
	noDocker    = engine.Candidate{Endpoint: engine.Endpoint{Kind: engine.KindDocker}, Missing: "not running: sudo systemctl start docker"}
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

// engineList is the engine row's list: "yes docker 29.1.0 (at …) · no podman [not installed]".
func engineList(s *Settings, h Host) string {
	var ls []string
	for _, r := range engineRow(s, h).Sub {
		l := r.Value() + " " + r.Label
		if r.Locked != nil {
			l += " [" + r.Locked() + "]"
		} else if r.Note != nil {
			l += " (" + r.Note() + ")"
		}
		ls = append(ls, l)
	}
	return strings.Join(ls, " · ")
}

// The engine row: shows the recorded engine; its list always has docker
// and podman, a missing one grey with why and not to pick, the picked one
// yes. Hidden for a vm.
func TestEngineRow(t *testing.T) {
	// Docker; Podman not installed.
	s, h := engineHost(testDocker.Host, testDocker, noPodman)
	r := rowNamed(Rows(s, h), "engine")
	if r.Label != "engine" || r.Hidden() || r.Sub == nil {
		t.Fatalf("no engine row: %+v", r)
	}
	if v, n := r.Value(), r.Note(); v != "docker 29.1.0" || n != "at unix:///var/run/docker.sock, the only one here" {
		t.Errorf("one engine: %q · %q", v, n)
	}
	if got, want := engineList(s, h), "yes docker 29.1.0 (at unix:///var/run/docker.sock) · no podman [not installed]"; got != want {
		t.Errorf("list: %s\nwant %s", got, want)
	}
	if grey := r.Sub[1]; grey.Move != nil || !grey.Lead {
		t.Error("podman not installed: can be picked")
	}

	// Two, the recorded one (podman, second) picked.
	s, h = engineHost(testPodman.Host, testDocker, testPodman)
	r = rowNamed(Rows(s, h), "engine")
	if v := r.Value(); v != "podman 5.4.2 (rootless)" {
		t.Errorf("recorded: %q", v)
	}
	r.Sub[0].Move(0)
	if s.EngineHost != testDocker.Host || s.Engine != engine.KindDocker || r.Value() != "docker 29.1.0" {
		t.Errorf("pick docker: %s %s %q", s.Engine, s.EngineHost, r.Value())
	}
	r.Sub[0].Move(0) // picked stays picked: one always is
	if s.EngineHost != testDocker.Host {
		t.Errorf("docker again: %s", s.EngineHost)
	}
	if got, want := engineList(s, h), "yes docker 29.1.0 (at unix:///var/run/docker.sock) · no podman 5.4.2 (rootless) (at unix:///run/user/1000/podman/podman.sock)"; got != want {
		t.Errorf("list: %s\nwant %s", got, want)
	}

	// The named one says so.
	s, h = engineHost(namedPodman.Host, noDocker, namedPodman, testPodman)
	if got, want := engineList(s, h), "no docker [not running: sudo systemctl start docker] · yes podman 5.4.2 (rootless) (at unix:///tmp/p.sock · $DOCKER_HOST) · no podman 5.4.2 (rootless) (at unix:///run/user/1000/podman/podman.sock)"; got != want {
		t.Errorf("named: %s\nwant %s", got, want)
	}

	// The recorded engine does not answer: picked, in its kind's place
	// with its kind's why; another can be picked.
	s, h = engineHost("", testDocker, noPodman)
	s.Engine, s.EngineHost = engine.KindPodman, "unix:///run/user/1000/podman/podman.sock"
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "podman" || n != "at unix:///run/user/1000/podman/podman.sock, does not answer now · not installed" {
		t.Errorf("down: %q · %q", v, n)
	}
	if got, want := engineList(s, h), "no docker 29.1.0 (at unix:///var/run/docker.sock) · yes podman (at unix:///run/user/1000/podman/podman.sock · not installed)"; got != want {
		t.Errorf("down list: %s\nwant %s", got, want)
	}
	r.Sub[0].Move(0)
	if s.EngineHost != testDocker.Host {
		t.Errorf("pick from the down one: %s", s.EngineHost)
	}

	// No engine to pick.
	s, h = engineHost("", noDocker, noPodman)
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "none" || !strings.Contains(n, "no engine for container machines answers here") {
		t.Errorf("none: %q · %q", v, n)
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
