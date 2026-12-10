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

// clashWhy is podman's unfit beside docker on alma8 (the shipped one's
// shape: EL 8's podman needs runc, Docker's containerd.io refuses it).
const clashWhy = "EL 8's podman needs EL 8's runc; take one of them"

// clashHost has docker and podman as shipped on alma8: docker vm only,
// podman not with docker there (only podman's unfit says so).
var clashHost = Host{CPUs: 4, MemMiB: 8192, VMs: true, Engine: true, Features: []FeatureChoice{
	{Name: "build", Summary: "b"},
	{Name: "docker", Summary: "d", Requires: &guest.Requires{Kind: []string{"vm"}}},
	{Name: "podman", Summary: "p", Requires: &guest.Requires{Unfit: []guest.Unfit{{Linux: []string{"alma8"}, Features: []string{"docker"}, Why: clashWhy}}}},
}}

// Start and setup refuse podman and docker together on alma8, with
// podman's why; each alone, and both on alma9, fit.
func TestFeatureMisfitClash(t *testing.T) {
	s := Settings{Backend: engine.BackendVM, Distro: "alma8", Features: "build,docker,podman"}
	want := "feature podman does not go with docker on alma8: " + clashWhy + "; change it in vmchamp setup"
	if err := s.FeatureMisfit(clashHost.RequiresOf); err == nil || err.Error() != want {
		t.Errorf("both on alma8: %v, want %q", err, want)
	}
	if err := s.SaveMisfit(clashHost); err == nil || err.Error() != want {
		t.Errorf("save, both on alma8: %v", err)
	}
	for _, fs := range []string{"build,docker", "build,podman"} {
		s.Features = fs
		if err := s.FeatureMisfit(clashHost.RequiresOf); err != nil {
			t.Errorf("%s on alma8: %v", fs, err)
		}
	}
	for _, d := range []string{"alma9", "alma10", "debian"} {
		s.Distro, s.Features = d, "docker,podman"
		if err := s.FeatureMisfit(clashHost.RequiresOf); err != nil {
			t.Errorf("both on %s: %v", d, err)
		}
	}
}

// The form on alma8: podman and docker lock each other, set together
// (KEY=VALUE) they are refused, a switch to alma8 with both on drops podman, and from a
// settings file podman's note says why.
func TestFeatureRowsClash(t *testing.T) {
	s := Proposal(Defaults(clashHost), clashHost)
	s.Backend, s.Distro, s.Features = engine.BackendVM, "alma9", "build,docker,podman"
	var linux, version, features, docker, podman ui.Row
	for _, r := range Rows(&s, clashHost) {
		switch r.Label {
		case "linux":
			linux = r
		case "version":
			version = r
		case "features":
			features = r
		}
	}
	for _, r := range features.Sub {
		switch r.Label {
		case "docker":
			docker = r
		case "podman":
			podman = r
		}
	}
	if linux.Move == nil || version.Move == nil || docker.Label == "" || podman.Label == "" {
		t.Fatal("rows missing")
	}
	if docker.Locked() != "" || podman.Locked() != "" || podman.Note() != "p" {
		t.Fatalf("alma9: docker locked %q, podman locked %q note %q", docker.Locked(), podman.Locked(), podman.Note())
	}
	if version.Move(1); s.Distro != "alma8" {
		t.Fatalf("version → from alma9: %s", s.Distro)
	}
	if s.Features != "build,docker" {
		t.Errorf("switched to alma8 with both: features %q, want build,docker", s.Features)
	}
	if got, want := podman.Locked(), "not with docker on alma8: "+clashWhy; got != want {
		t.Errorf("podman beside docker: locked %q, want %q", got, want)
	}
	podman.Move(1) // the form does not move a locked row; were it moved, it drops out at once
	if s.Features != "build,docker" {
		t.Errorf("podman moved on beside docker: features %q", s.Features)
	}
	if err := s.Set(clashHost, "features", "docker podman"); err == nil || !strings.Contains(err.Error(), "does not go with docker on alma8") {
		t.Errorf("docker podman on alma8: %v", err)
	}
	s.Features = "podman"
	if got, want := docker.Locked(), "not with podman on alma8: "+clashWhy; got != want {
		t.Errorf("docker beside podman: locked %q, want %q", got, want)
	}
	if podman.Locked() != "" {
		t.Errorf("podman alone: locked %q", podman.Locked())
	}
	s.Features = "docker,podman" // from a settings file
	if got := podman.Note(); got != "does not fit: not with docker on alma8: "+clashWhy {
		t.Errorf("both on from a file: podman note %q", got)
	}
	for range 20 { // ← to the first Linux, debian
		linux.Move(-1)
	}
	if s.Distro != "debian" || s.Features != "docker,podman" {
		t.Errorf("debian: %s, features %q", s.Distro, s.Features)
	}
	if docker.Locked() != "" || podman.Note() != "p" {
		t.Errorf("debian: docker locked %q, podman note %q", docker.Locked(), podman.Note())
	}
}

// dropMisfitFeatures on alma8 takes podman out beside docker, nothing
// else; on alma9 both stay.
func TestDropMisfitFeaturesClash(t *testing.T) {
	s := Settings{Backend: engine.BackendVM, Distro: "alma8", Features: "build,docker,podman"}
	s.dropMisfitFeatures(clashHost)
	if s.Features != "build,docker" {
		t.Errorf("alma8: %q", s.Features)
	}
	s = Settings{Backend: engine.BackendVM, Distro: "alma9", Features: "build,docker,podman"}
	s.dropMisfitFeatures(clashHost)
	if s.Features != "build,docker,podman" {
		t.Errorf("alma9: %q", s.Features)
	}
}

// The questions on alma8 list the clash beside both and refuse the
// pair until the answer is one of them.
func TestAskFeaturesClash(t *testing.T) {
	s := Settings{Backend: engine.BackendVM, Distro: "alma8", Features: "build"}
	var out strings.Builder
	got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("docker podman\npodman\n")), &out, clashHost, s)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	o := out.String()
	if got != "podman" || !strings.Contains(o, "feature podman does not go with docker on alma8") ||
		!strings.Contains(o, "docker: d (not with podman on alma8)") || !strings.Contains(o, "podman: p (not with docker on alma8)") {
		t.Errorf("got %q\n%s", got, o)
	}
	s.Distro = "alma9"
	out.Reset()
	if got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("docker podman\n")), &out, clashHost, s); err != nil || got != "docker,podman" || strings.Contains(out.String(), "not with") {
		t.Errorf("alma9: %q, %v\n%s", got, err, out.String())
	}
}
