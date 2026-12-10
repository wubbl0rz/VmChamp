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

// rootlessWhy is how setup shows the feature podman on a container
// machine on rootless Podman: the reason start refuses it with.
const rootlessWhy = "not in a container machine on rootless Podman: rootless containers in it would need subordinate ids its user namespace does not have; use rootful Docker or the vm backend"

// podmanHost has a feature for rootless containers (podman) and one
// that only makes user namespaces (chrome), on rootless Podman.
var podmanHost = Host{CPUs: 4, MemMiB: 8192, VMs: true, Engine: true, EngineCaps: engine.EngineCaps{Podman: true, Rootless: true}, Features: []FeatureChoice{
	{Name: "build", Summary: "b"},
	{Name: "chrome", Summary: "c", Requires: &guest.Requires{UserNS: true}},
	{Name: "podman", Summary: "p", Requires: &guest.Requires{UserNS: true, Setuid: true}},
}}

// On rootless Podman, podman is locked with start's reason in a container
// machine and dropped on a switch to container; choosable in a vm and on
// rootful Podman.
func TestFeatureRowsRootlessPodman(t *testing.T) {
	s := Proposal(Defaults(podmanHost), podmanHost)
	s.Backend, s.Distro, s.Features = engine.BackendVM, "debian", "build,podman"
	var backend, features, podman, chrome ui.Row
	for _, r := range Rows(&s, podmanHost) {
		switch r.Label {
		case "backend":
			backend = r
		case "features":
			features = r
		}
	}
	for _, r := range features.Sub {
		switch r.Label {
		case "podman":
			podman = r
		case "chrome":
			chrome = r
		}
	}
	if podman.Locked() != "" || podman.Note() != "p" {
		t.Fatalf("vm: podman locked %q note %q", podman.Locked(), podman.Note())
	}
	if backend.Move(1); s.Backend != engine.BackendContainer {
		t.Fatalf("backend → %s", s.Backend)
	}
	if s.Features != "build" || podman.Locked() != rootlessWhy {
		t.Errorf("backend container: features %q, podman locked %q", s.Features, podman.Locked())
	}
	if chrome.Locked() != "" {
		t.Errorf("chrome locked %q", chrome.Locked())
	}
	if err := s.Set(podmanHost, "features", "build podman"); err == nil || !strings.Contains(err.Error(), "rootless Podman") || s.Features != "build" {
		t.Errorf("podman on rootless Podman: %v, %q", err, s.Features)
	}
	if err := s.Set(podmanHost, "features", "build chrome"); err != nil {
		t.Errorf("chrome: %v", err)
	}
	s.Features = "podman" // from a settings file
	if podman.Locked() != "" || podman.Note() != "does not fit: "+rootlessWhy {
		t.Errorf("on, not fitting: locked %q note %q", podman.Locked(), podman.Note())
	}

	rootful := podmanHost
	rootful.EngineCaps.Rootless = false
	s = Proposal(Defaults(rootful), rootful)
	s.Backend, s.Features = engine.BackendContainer, ""
	if podman := rowNamed(rowNamed(Rows(&s, rootful), "features").Sub, "podman"); podman.Locked() != "" {
		t.Errorf("rootful Podman: podman locked %q", podman.Locked())
	}
	if err := s.Set(rootful, "features", "podman"); err != nil || s.Features != "podman" {
		t.Errorf("rootful Podman: %v, %q", err, s.Features)
	}
}

// The questions on rootless Podman: podman listed as not here with
// start's reason, refused until the answer is without it.
func TestAskFeaturesRootlessPodman(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "build"}
	var out strings.Builder
	got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("podman\nchrome\n")), &out, podmanHost, s)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got != "chrome" || !strings.Contains(out.String(), "(not here: "+rootlessWhy+")") || !strings.Contains(out.String(), "feature podman does not fit a container machine on rootless Podman") {
		t.Errorf("got %q\n%s", got, out.String())
	}
	// Before asking, the questions take it out of the proposal.
	s.Features = "build,podman"
	s.dropMisfitFeatures(podmanHost)
	if s.Features != "build" {
		t.Errorf("proposal: %q", s.Features)
	}
}

// Setup's save refuses podman in a container machine on rootless
// Podman as start does; in a vm or on rootful Podman it saves.
func TestSaveMisfitRootlessPodman(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "build,podman"}
	if err := s.SaveMisfit(podmanHost); err == nil || !strings.Contains(err.Error(), "feature podman does not fit a container machine on rootless Podman") {
		t.Errorf("rootless Podman: %v", err)
	}
	rootful := podmanHost
	rootful.EngineCaps.Rootless = false
	if err := s.SaveMisfit(rootful); err != nil {
		t.Errorf("rootful Podman: %v", err)
	}
	s.Backend = engine.BackendVM
	if err := s.SaveMisfit(podmanHost); err != nil {
		t.Errorf("vm: %v", err)
	}
}

// The sudo help warns of root on the host only on a rootful engine:
// Docker (also when setup did not ask the engine) and rootful Podman,
// not on rootless Podman or rootless Docker, nor on vm.
func TestSudoHelpEngine(t *testing.T) {
	const warn = "root on the host"
	for _, c := range []struct {
		name             string
		backend          string
		podman, rootless bool
		want             string // "": no warning
	}{
		{"docker", engine.BackendContainer, false, false, "careful on Docker"},
		{"rootful podman", engine.BackendContainer, true, false, "careful on rootful Podman"},
		{"rootless podman", engine.BackendContainer, true, true, ""},
		{"rootless docker", engine.BackendContainer, false, true, ""},
		{"vm", engine.BackendVM, false, false, ""},
	} {
		h := SudoHelp(c.backend, Host{EngineCaps: engine.EngineCaps{Podman: c.podman, Rootless: c.rootless}})
		switch {
		case c.want == "" && strings.Contains(h, warn):
			t.Errorf("%s: %q warns", c.name, h)
		case c.want != "" && (!strings.Contains(h, warn) || !strings.Contains(h, c.want)):
			t.Errorf("%s: %q, want %q", c.name, h, c.want)
		}
	}
}
