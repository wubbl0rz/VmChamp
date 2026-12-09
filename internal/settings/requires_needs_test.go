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

const innerNeeds = "needs docker or podman, or nested"

// needsHost has features that need others or nested: vmchamp (docker
// or podman or nested, as the built-in one), kvmonly (nested),
// needsbuild (build).
var needsHost = Host{CPUs: 4, MemMiB: 8192, VMs: true, Engine: true, Features: []FeatureChoice{
	{Name: "build", Summary: "b"},
	{Name: "docker", Summary: "d", Requires: &guest.Requires{Kind: []string{"vm"}, Hint: "in a container take podman (docker as its alias)"}},
	{Name: "kvmonly", Summary: "k", Requires: &guest.Requires{KVM: true}},
	{Name: "needsbuild", Summary: "n", Requires: &guest.Requires{Features: []string{"build"}}},
	{Name: "podman", Summary: "p"},
	{Name: "vmchamp", Summary: "v", Requires: &guest.Requires{Any: []guest.Alternative{{Features: []string{"docker"}}, {Features: []string{"podman"}}, {KVM: true}}}},
}}

// start and setup's save refuse features whose needs are not met, each
// rule met and unmet.
func TestFeatureMisfitNeeds(t *testing.T) {
	for _, tc := range []struct {
		s    Settings
		want string // "" fits
	}{
		{Settings{Backend: engine.BackendVM, Distro: "debian", Features: "vmchamp"}, "feature vmchamp " + innerNeeds + "; turn on what it needs, or turn vmchamp off, in vmchamp setup"},
		{Settings{Backend: engine.BackendVM, Distro: "debian", Features: "docker,vmchamp"}, ""},
		{Settings{Backend: engine.BackendVM, Distro: "debian", Features: "podman,vmchamp"}, ""},
		{Settings{Backend: engine.BackendVM, Distro: "debian", Nested: true, Features: "vmchamp"}, ""},
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "podman,vmchamp"}, ""},
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "vmchamp"}, "feature vmchamp needs podman; turn on what it needs"},
		// nested is a vm's only
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Nested: true, Features: "vmchamp"}, "feature vmchamp needs podman"},
		{Settings{Backend: engine.BackendVM, Distro: "debian", Nested: true, Features: "kvmonly"}, ""},
		{Settings{Backend: engine.BackendVM, Distro: "debian", Features: "kvmonly"}, "feature kvmonly needs nested; turn on what it needs, or turn kvmonly off"},
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "kvmonly"}, "feature kvmonly does not fit this machine (backend container, linux debian): needs a vm with nested; turn it off, or change backend or linux, in vmchamp setup"},
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "build,needsbuild"}, ""},
		{Settings{Backend: engine.BackendContainer, Distro: "debian", Features: "needsbuild"}, "feature needsbuild needs build;"},
	} {
		err := tc.s.FeatureMisfit(needsHost.RequiresOf)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%+v: %v", tc.s, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%+v: %v, want %q", tc.s, err, tc.want)
		}
	}
}

// formRows are the rows of the form of s on needsHost by label, the
// features' Sub ones too ("f:" and the name), and advanced's.
func formRows(s *Settings) map[string]ui.Row {
	rs := map[string]ui.Row{}
	for _, r := range Rows(s, needsHost) {
		rs[r.Label] = r
		for _, sub := range r.Sub {
			switch {
			case r.Label == "advanced":
				rs[sub.Label] = sub
			case sub.Label != "":
				rs["f:"+sub.Label] = sub
			}
		}
	}
	return rs
}

// The form never switches anything on by itself: vmchamp is locked
// with what it needs until one of them is on; switching that off again
// takes vmchamp out at once. Nested likewise, and nested stays off.
func TestFeatureRowsNeeds(t *testing.T) {
	s := Proposal(Defaults(needsHost), needsHost)
	s.Backend, s.Distro, s.Features, s.Nested = engine.BackendVM, "debian", "", false
	rs := formRows(&s)
	inner, docker, podman, nested := rs["f:vmchamp"], rs["f:docker"], rs["f:podman"], rs["nested"]
	if got := inner.Locked(); got != innerNeeds {
		t.Fatalf("vmchamp alone: locked %q", got)
	}
	if inner.Note() != "v" {
		t.Errorf("note %q", inner.Note())
	}
	// docker on: vmchamp choosable, then on; docker off: vmchamp off.
	docker.Move(1)
	if s.Features != "docker" || inner.Locked() != "" {
		t.Fatalf("docker on: %q, locked %q", s.Features, inner.Locked())
	}
	inner.Move(1)
	if s.Features != "docker,vmchamp" {
		t.Fatalf("vmchamp on: %q", s.Features)
	}
	docker.Move(-1)
	if s.Features != "" || inner.Locked() != innerNeeds {
		t.Errorf("docker off: %q, locked %q", s.Features, inner.Locked())
	}
	// podman alike.
	podman.Move(1)
	inner.Move(1)
	if s.Features != "podman,vmchamp" {
		t.Fatalf("podman: %q", s.Features)
	}
	podman.Move(-1)
	if s.Features != "" {
		t.Errorf("podman off: %q", s.Features)
	}
	// nested alike: on by the person only.
	if s.Nested {
		t.Fatal("nested switched on")
	}
	nested.Move(1)
	if inner.Locked() != "" || rs["f:kvmonly"].Locked() != "" {
		t.Fatalf("nested: locked %q", inner.Locked())
	}
	inner.Move(1)
	rs["f:kvmonly"].Move(1)
	if s.Features != "kvmonly,vmchamp" {
		t.Fatalf("nested: %q", s.Features)
	}
	nested.Move(-1)
	if s.Nested || s.Features != "" || inner.Locked() != innerNeeds || rs["f:kvmonly"].Locked() != "needs nested" {
		t.Errorf("nested off: %v %q locked %q", s.Nested, s.Features, inner.Locked())
	}
	// Two of its alternatives on: one off keeps it.
	docker.Move(1)
	podman.Move(1)
	inner.Move(1)
	docker.Move(-1)
	if s.Features != "podman,vmchamp" {
		t.Errorf("one of two off: %q", s.Features)
	}
	// The backend: docker in a vm goes with it in a container, and so
	// does vmchamp that needed it; there it needs podman.
	podman.Move(-1)
	docker.Move(1)
	inner.Move(1)
	if rs["backend"].Move(1); s.Backend != engine.BackendContainer {
		t.Fatalf("backend → %s", s.Backend)
	}
	if s.Features != "" || inner.Locked() != "needs podman" || rs["f:kvmonly"].Locked() != "needs a vm with nested" {
		t.Errorf("backend container: %q, locked %q, kvmonly %q", s.Features, inner.Locked(), rs["f:kvmonly"].Locked())
	}
	// A chain: needsbuild goes with build.
	rs["f:build"].Move(1)
	rs["f:needsbuild"].Move(1)
	if s.Features != "build,needsbuild" {
		t.Fatalf("chain: %q", s.Features)
	}
	rs["f:build"].Move(-1)
	if s.Features != "" {
		t.Errorf("build off: %q", s.Features)
	}
	// As KEY=VALUE: refused with what it needs, never filled in.
	if err := s.Set(needsHost, "features", "vmchamp"); err == nil || !strings.Contains(err.Error(), "needs podman") || s.Features != "" {
		t.Errorf("vmchamp: %v, %q", err, s.Features)
	}
	if err := s.Set(needsHost, "features", "vmchamp podman"); err != nil || s.Features != "podman,vmchamp" {
		t.Errorf("vmchamp podman: %v, %q", err, s.Features)
	}
	// From a settings file, not fitting: says so, can be turned off.
	s.Features = "vmchamp"
	if inner.Locked() != "" || inner.Note() != "does not fit: needs podman" {
		t.Errorf("from a file: locked %q note %q", inner.Locked(), inner.Note())
	}
	if s.Nested {
		t.Error("nested switched on")
	}
}

// The questions: vmchamp refused until what it needs is typed with it;
// the list says what it needs.
func TestAskFeaturesNeeds(t *testing.T) {
	s := Settings{Backend: engine.BackendVM, Distro: "debian"}
	var out strings.Builder
	got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("vmchamp\ndocker vmchamp\n")), &out, needsHost, s)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got != "docker,vmchamp" || !strings.Contains(out.String(), "feature vmchamp "+innerNeeds) {
		t.Errorf("got %q\n%s", got, out.String())
	}
	s.Nested = true
	out.Reset()
	if got, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("vmchamp\n")), &out, needsHost, s); err != nil || got != "vmchamp" {
		t.Errorf("nested: %q %v\n%s", got, err, out.String())
	}
	s = Settings{Backend: engine.BackendContainer, Distro: "debian"}
	out.Reset()
	if _, err := askFeatures(context.Background(), bufio.NewReader(strings.NewReader("?\npodman vmchamp\n")), &out, needsHost, s); err != nil || !strings.Contains(out.String(), "vmchamp: v (needs podman)") || !strings.Contains(out.String(), "kvmonly: k (not here: needs a vm with nested)") {
		t.Errorf("help: %v\n%s", err, out.String())
	}
}

// start's check, on the built-in features: vmchamp alone is refused
// with what it needs, the message verbatim.
func TestFeatureMisfitBuiltinVmchamp(t *testing.T) {
	cat, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	of := guest.CatalogLookup(cat)
	s := Settings{Backend: engine.BackendVM, Distro: "debian", Features: "vmchamp"}
	if err := s.FeatureMisfit(of); err == nil || err.Error() != "feature vmchamp needs docker or podman, or nested; turn on what it needs, or turn vmchamp off, in vmchamp setup" {
		t.Errorf("vm: %v", err)
	}
	s.Backend, s.Features = engine.BackendContainer, "podman,vmchamp"
	if err := s.FeatureMisfit(of); err == nil || err.Error() != "feature vmchamp does not fit this machine (backend container, linux debian): vm only: a container machine cannot run machines of its own; turn it off, or change backend or linux, in vmchamp setup" {
		t.Errorf("container: %v", err)
	}
	for _, s := range []Settings{
		{Backend: engine.BackendVM, Distro: "fedora", Features: "podman,vmchamp"},
		{Backend: engine.BackendVM, Distro: "alma9", Features: "docker,vmchamp"},
		{Backend: engine.BackendVM, Distro: "arch", Nested: true, Features: "vmchamp"},
	} {
		if err := s.FeatureMisfit(of); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}
