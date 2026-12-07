package settings

import (
	"bufio"
	"context"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

var (
	testDocker  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///var/run/docker.sock", Kind: engine.KindDocker}, Version: "docker 29.1.0"}
	testPodman  = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2", Rootless: true}
	testRootful = engine.Candidate{Endpoint: engine.Endpoint{Host: "unix:///run/podman/podman.sock", Kind: engine.KindPodman}, Version: "podman 5.4.2",
		Refused: "rootful Podman is not supported for container machines: use your own rootless Podman"}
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

// The engine row of a container: always there, the engine the settings
// record chosen; with one engine it only shows it, with two ←→ and
// typing pick (the settings record it); refused engines are named, with
// why in the help, never picked. Hidden for a vm.
func TestEngineRow(t *testing.T) {
	// One engine, a refused one beside it.
	s, h := engineHost(testDocker.Host, testDocker, testRootful)
	r := rowNamed(Rows(s, h), "engine")
	if r.Label != "engine" || r.Hidden() {
		t.Fatalf("no engine row: %+v", r)
	}
	if v, n := r.Value(), r.Note(); v != "docker 29.1.0" || !strings.Contains(n, "at unix:///var/run/docker.sock, the only one here") || !strings.Contains(n, "not offered: podman 5.4.2") {
		t.Errorf("one engine: %q · %q", v, n)
	}
	if r.Move != nil || r.Set != nil {
		t.Error("one engine: a choice")
	}
	if !strings.Contains(r.Help, "Not offered: podman 5.4.2 at unix:///run/podman/podman.sock: rootful Podman is not supported") {
		t.Errorf("help: %q", r.Help)
	}

	// Two, the recorded one (podman, second) chosen.
	s, h = engineHost(testPodman.Host, testDocker, testRootful, testPodman)
	r = rowNamed(Rows(s, h), "engine")
	if v := r.Value(); v != "podman 5.4.2 (rootless)" {
		t.Errorf("recorded: %q", v)
	}
	r.Move(-1)
	if s.EngineHost != testDocker.Host || s.Engine != engine.KindDocker || r.Value() != "docker 29.1.0" {
		t.Errorf("←: %s %s %q", s.Engine, s.EngineHost, r.Value())
	}
	r.Move(-1) // stops at the first, the refused one is none of them
	if s.EngineHost != testDocker.Host {
		t.Errorf("← at the first: %s", s.EngineHost)
	}
	if err := r.Set("podman"); err != nil || s.EngineHost != testPodman.Host {
		t.Errorf("typed podman: %s %v", s.EngineHost, err)
	}
	if err := r.Set(testDocker.Host); err != nil || s.EngineHost != testDocker.Host {
		t.Errorf("typed the address: %s %v", s.EngineHost, err)
	}
	if err := r.Set("unix:///run/podman/podman.sock"); err == nil || s.EngineHost != testDocker.Host {
		t.Errorf("typed the refused one: %s %v", s.EngineHost, err)
	}

	// The recorded engine does not answer: still chosen, said so.
	s, h = engineHost("", testDocker)
	s.Engine, s.EngineHost = engine.KindPodman, "unix:///run/user/1000/podman/podman.sock"
	r = rowNamed(Rows(s, h), "engine")
	if v, n := r.Value(), r.Note(); v != "podman" || !strings.Contains(n, "does not answer now") {
		t.Errorf("down: %q · %q", v, n)
	}
	r.Move(1)
	if s.EngineHost != testDocker.Host {
		t.Errorf("→ from the down one: %s", s.EngineHost)
	}

	// A vm: hidden.
	s.Backend = engine.BackendVM
	if !rowNamed(Rows(s, h), "engine").Hidden() {
		t.Error("vm: engine row shown")
	}
}

// The engine picked decides what fits: on rootless Podman, a feature for
// rootless containers in the machine does not (NestedContainersMisfit),
// on Docker it does; and the sudo help warns of root on the host on
// Docker only.
func TestEngineRowCaps(t *testing.T) {
	s, h := engineHost(testDocker.Host, testDocker, testPodman)
	if got := SudoHelp(s.Backend, h.onEngineOf(s)); !strings.Contains(got, "Docker") {
		t.Errorf("docker: %q", got)
	}
	s.EngineHost = testPodman.Host
	if got := h.onEngineOf(s).EngineCaps; !got.RootlessPodman() {
		t.Errorf("podman: %+v", got)
	}
	if got := SudoHelp(s.Backend, h.onEngineOf(s)); strings.Contains(got, "Docker") {
		t.Errorf("podman sudo help: %q", got)
	}
}

// Without a form: the engine asked by number (Enter keeps the
// recorded), its kind or address; one engine is only named; the refused
// named with why.
func TestAskEngine(t *testing.T) {
	for in, want := range map[string]string{"\n": testPodman.Host, "1\n": testDocker.Host, "x\n3\ndocker\n": testDocker.Host} {
		s, h := engineHost(testPodman.Host, testDocker, testRootful, testPodman)
		var out strings.Builder
		got, err := askEngine(context.Background(), bufio.NewReader(strings.NewReader(in)), &out, *s, h)
		if err != nil || got.EngineHost != want {
			t.Errorf("%q: %s %v\n%s", in, got.EngineHost, err, out.String())
		}
		for _, l := range []string{
			"engine podman 5.4.2 at unix:///run/podman/podman.sock not offered: rootful Podman is not supported",
			"  1  docker 29.1.0 at unix:///var/run/docker.sock",
			"  2  podman 5.4.2 (rootless) at unix:///run/user/1000/podman/podman.sock",
		} {
			if !strings.Contains(out.String(), l) {
				t.Errorf("%q: no %q in\n%s", in, l, out.String())
			}
		}
	}
	s, h := engineHost("", testDocker)
	var out strings.Builder
	got, err := askEngine(context.Background(), bufio.NewReader(strings.NewReader("")), &out, *s, h)
	if err != nil || got.EngineHost != testDocker.Host || !strings.Contains(out.String(), "engine docker 29.1.0: at unix:///var/run/docker.sock, the only one here") {
		t.Errorf("one: %s %v\n%s", got.EngineHost, err, out.String())
	}
}
