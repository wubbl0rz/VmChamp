package settings

import (
	"bufio"
	"context"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

const dockerWhy = "vm only: in a container take podman (docker as its alias)"

var requiresHost = Host{CPUs: 4, MemMiB: 8192, VMs: true, Engine: true, Features: []FeatureChoice{
	{Name: "build", Summary: "b"},
	{Name: "docker", Summary: "d", Requires: &guest.Requires{Kind: []string{"vm"}, Hint: "in a container take podman (docker as its alias)"}},
	{Name: "fed", Summary: "f", Requires: &guest.Requires{Linux: []string{"fedora"}}},
	{Name: "podman", Summary: "p"},
}}

// A feature that does not fit the backend or the Linux is refused, with
// why.
func TestFeatureMisfit(t *testing.T) {
	s := Settings{Backend: engine.BackendVM, Distro: "debian", Features: "build,docker"}
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err != nil {
		t.Errorf("vm: %v", err)
	}
	s.Backend = engine.BackendContainer
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err == nil || !strings.Contains(err.Error(), "feature docker") || !strings.Contains(err.Error(), dockerWhy) {
		t.Errorf("docker on container: %v", err)
	}
	s.Features = "fed"
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err == nil || !strings.Contains(err.Error(), "only on fedora") {
		t.Errorf("fed on debian: %v", err)
	}
	s.Distro = "fedora-rawhide"
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err != nil {
		t.Errorf("fed on fedora-rawhide: %v", err)
	}
	// No such feature (start says so elsewhere): fits.
	s.Features = "nope"
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err != nil {
		t.Errorf("nope: %v", err)
	}
	// Settings without a Linux are of the default one (Linux), for
	// requires too.
	s = Settings{Backend: engine.BackendVM, Features: "fed"}
	if err := s.FeatureMisfit(requiresHost.RequiresOf); err == nil || !strings.Contains(err.Error(), "a vm with debian:") {
		t.Errorf("fed on the default: %v", err)
	}
	deb := func(n string) (*guest.Requires, bool) { return &guest.Requires{Linux: []string{"debian"}}, true }
	if err := s.FeatureMisfit(deb); err != nil {
		t.Errorf("a debian feature on the default (debian): %v", err)
	}
	if m := s.Machine(); m.Distro != "debian" {
		t.Errorf("machine's linux %q", m.Distro)
	}
}

// The form: docker is dimmed with the reason on backend container (it
// cannot be switched on, as KEY=VALUE it is refused); changing the backend or
// the Linux takes out what no longer fits; one on from the file that
// does not fit says so.
func TestFeatureRowsRequires(t *testing.T) {
	s := Proposal(Defaults(requiresHost), requiresHost)
	s.Backend, s.Distro, s.Features = engine.BackendVM, "debian", "build,docker"
	var backend, linux, features, docker, fed ui.Row
	for _, r := range Rows(&s, requiresHost) {
		switch r.Label {
		case "backend":
			backend = r
		case "linux":
			linux = r
		case "features":
			features = r
		}
	}
	for _, r := range features.Sub {
		switch r.Label {
		case "docker":
			docker = r
		case "fed":
			fed = r
		}
	}
	if docker.Locked() != "" || docker.Note() != "d" {
		t.Fatalf("vm: docker locked %q note %q", docker.Locked(), docker.Note())
	}
	if fed.Locked() != "only on fedora" {
		t.Errorf("fed on debian: %q", fed.Locked())
	}
	if backend.Move(1); s.Backend != engine.BackendContainer {
		t.Fatalf("backend → %s", s.Backend)
	}
	if s.Features != "build" || docker.Locked() != dockerWhy {
		t.Errorf("backend container: features %q, docker locked %q", s.Features, docker.Locked())
	}
	if err := s.Set(requiresHost, "features", "build docker"); err == nil || !strings.Contains(err.Error(), dockerWhy) || s.Features != "build" {
		t.Errorf("docker on container: %v, %q", err, s.Features)
	}
	// From a settings file: on where it does not fit.
	s.Features = "docker"
	if docker.Locked() != "" || docker.Note() != "does not fit: "+dockerWhy {
		t.Errorf("on, not fitting: locked %q note %q", docker.Locked(), docker.Note())
	}
	if backend.Move(-1); s.Backend != engine.BackendVM {
		t.Fatalf("backend ← %s", s.Backend)
	}
	// From alma10 (as from a file) ← to the Linux before, fedora.
	s.Distro, s.Features = "alma10", "docker,fed"
	if linux.Move(-1); s.Distro != "fedora" || s.Features != "docker,fed" || fed.Locked() != "" {
		t.Errorf("fedora: %s %q", s.Distro, s.Features)
	}
	linux.Move(-1) // ubuntu
	if linux.Move(-1); s.Distro != "debian" || s.Features != "docker" {
		t.Errorf("back to debian: %s %q", s.Distro, s.Features)
	}
}

// The questions: docker refused on backend container until the answer is
// without it.
func TestAskFeaturesRequires(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "build"}
	var out strings.Builder
	got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("docker\npodman\n")), &out, requiresHost, s)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got != "podman" || !strings.Contains(out.String(), dockerWhy) {
		t.Errorf("got %q\n%s", got, out.String())
	}
}
