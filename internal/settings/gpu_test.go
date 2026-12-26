package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestGPUKey(t *testing.T) {
	s, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"native\"\n"))
	if err != nil || s.GPU != engine.GPUNative {
		t.Fatalf("%+v %v", s, err)
	}
	if vm := s.VM(); vm["gpu"] != engine.GPUNative {
		t.Fatalf("VM %v", vm)
	}
	if out := string(s.Format("/p")); !strings.Contains(out, "gpu = \"native\"\n") {
		t.Fatalf("format:\n%s", out)
	}
	s, err = Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"off\"\n"))
	if err != nil || s.GPU != "" {
		t.Fatalf("off: %+v %v", s, err)
	}
	// Off is the default: no line, no key in VM (machines stay as they are).
	if out := string(s.Format("/p")); strings.Contains(out, "gpu") {
		t.Fatalf("format off:\n%s", out)
	}
	if _, ok := s.VM()["gpu"]; ok {
		t.Fatal("VM has gpu off")
	}
	if _, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"venus\"\n")); err == nil {
		t.Fatal("venus accepted")
	}
	if _, err := Parse([]byte("backend = \"container\"\ngpu = \"native\"\n")); err == nil || !strings.Contains(err.Error(), "only with backend vm") {
		t.Fatalf("container: %v", err)
	}
}

func TestSetGPU(t *testing.T) {
	s := &Settings{Backend: engine.BackendVM}
	if err := s.Set(Host{}, "gpu", "native"); err != nil || s.GPU != engine.GPUNative {
		t.Fatalf("%v %q", err, s.GPU)
	}
	if err := s.Set(Host{}, "gpu", "off"); err != nil || s.GPU != "" {
		t.Fatalf("%v %q", err, s.GPU)
	}
	c := &Settings{Backend: "container"}
	if err := c.Set(Host{}, "gpu", "native"); err == nil || !strings.Contains(err.Error(), "only with backend vm") {
		t.Fatalf("container: %v", err)
	}
}

func TestGPUMemoryKey(t *testing.T) {
	s, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"native\"\ngpu_memory = 8192\n"))
	if err != nil || s.GPUMemMiB != 8192 || s.VM()["gpu_memory"] != "8192" {
		t.Fatalf("%+v %v", s, err)
	}
	if out := string(s.Format("/p")); !strings.Contains(out, "gpu_memory = 8192\n") {
		t.Fatalf("format:\n%s", out)
	}
	if _, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu_memory = 8192\n")); err == nil {
		t.Fatal("gpu_memory without gpu accepted")
	}
	s = &Settings{Backend: engine.BackendVM, GPU: engine.GPUNative}
	if err := s.Set(Host{}, "gpu_memory", "6G"); err != nil || s.GPUMemMiB != 6144 {
		t.Fatalf("%v %d", err, s.GPUMemMiB)
	}
	if err := s.Set(Host{}, "gpu_memory", "100M"); err == nil {
		t.Fatal("100M accepted")
	}
	if err := s.Set(Host{}, "gpu_memory", "default"); err != nil || s.GPUMemMiB != 0 {
		t.Fatalf("default: %v %d", err, s.GPUMemMiB)
	}
	if out := string(s.Format("/p")); strings.Contains(out, "gpu_memory") {
		t.Fatalf("default written:\n%s", out)
	}
	s.GPUMemMiB = 4096
	if err := s.Set(Host{}, "gpu", "off"); err != nil || s.GPUMemMiB != 0 {
		t.Fatalf("off keeps the budget: %v %d", err, s.GPUMemMiB)
	}
}

// gpu native is refused where the host has no GPU for it (noGPU), with
// the reason, as backend vm without KVM: in the file and in Set.
func TestGPUNotHere(t *testing.T) {
	noGPU = func() string { return "this host has no GPU render node (/dev/dri/renderD*)" }
	defer func() { noGPU = func() string { return "" } }()
	_, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"native\"\n"))
	if err == nil || !strings.Contains(err.Error(), "line 4: gpu: native is not available on this host (this host has no GPU render node") {
		t.Fatalf("Parse: %v", err)
	}
	s := &Settings{Backend: engine.BackendVM}
	if err := s.Set(Host{}, "gpu", "native"); err == nil || !strings.Contains(err.Error(), "gpu: native is not available on this host (this host has no GPU render node") || s.GPU != "" {
		t.Fatalf("Set: %v %q", err, s.GPU)
	}
	// Off stays possible.
	if _, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\ngpu = \"off\"\n")); err != nil {
		t.Fatalf("off: %v", err)
	}
	if err := s.Set(Host{}, "gpu", "off"); err != nil {
		t.Fatalf("Set off: %v", err)
	}
}

// desktop-gpu needs gpu native: setup refuses it without (the form, a
// KEY=VALUE, features add: SaveMisfit), also when gpu goes off later,
// and start (FeatureMisfit) says the same.
func TestDesktopGPUNeedsGPU(t *testing.T) {
	h := Host{CPUs: 4, MemMiB: 8192, VMs: true, Features: []FeatureChoice{
		{Name: "desktop-gpu", Summary: "d", Requires: &guest.Requires{Kind: []string{"vm"}, Linux: []string{"cachyos"}, GPU: "without a GPU: feature desktop"}},
	}}
	const want = "feature desktop-gpu needs gpu=native (without a GPU: feature desktop)"
	s := Settings{Backend: engine.BackendVM, Distro: "cachyos", CPUs: 2, MemMiB: 2048, Features: "desktop-gpu"}
	if err := s.SaveMisfit(h); err == nil || err.Error() != want {
		t.Errorf("gpu off: %v, want %q", err, want)
	}
	if err := s.FeatureMisfit(h.RequiresOf); err == nil || err.Error() != want {
		t.Errorf("start, gpu off: %v", err)
	}
	if err := s.Set(h, "gpu", "native"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMisfit(h); err != nil {
		t.Errorf("gpu native: %v", err)
	}
	// KEY=VALUE features=desktop-gpu on a gpu native machine (setFeatures).
	if err := s.Set(h, "features", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(h, "features", "desktop-gpu"); err != nil || s.Features != "desktop-gpu" {
		t.Errorf("features=desktop-gpu, gpu native: %v %q", err, s.Features)
	}
	// Turned off later, desktop-gpu still on: refused the same.
	if err := s.Set(h, "gpu", "off"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMisfit(h); err == nil || err.Error() != want {
		t.Errorf("gpu turned off: %v", err)
	}
}

// gpuHost is a vm host of 32 GiB with desktop and desktop-gpu as shipped.
func gpuHost(t *testing.T) Host {
	t.Helper()
	cat, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	h := Host{CPUs: 8, MemMiB: 32768, VMs: true, Engine: true}
	for _, n := range []string{"desktop", guest.PlasmaFeature} {
		h.Features = append(h.Features, FeatureChoice{Name: n, Summary: n, Requires: cat[n].Requires})
	}
	return h
}

// The form's gpu row: off ↔ native; off takes out desktop-gpu and the
// GPU memory budget; gpu memory shows only while native.
func TestGPURow(t *testing.T) {
	h := gpuHost(t)
	s := Settings{Backend: engine.BackendVM, Distro: "cachyos", CPUs: 2, MemMiB: 2048}
	r, mem := gpuRow(&s, h), gpuMemRow(&s, h)
	if r.Value() != "off" || r.Locked() != "" || r.Unusable() != "" || r.Hidden() || !mem.Hidden() {
		t.Fatalf("off: %q %q %q %v %v", r.Value(), r.Locked(), r.Unusable(), r.Hidden(), mem.Hidden())
	}
	if first, last := r.Ends(); !first || last {
		t.Errorf("off ends: %v %v", first, last)
	}
	r.Move(1)
	if s.GPU != engine.GPUNative || r.Value() != "native" || !strings.Contains(r.Note(), "AMD GPU") || mem.Hidden() {
		t.Fatalf("native: %q %q %v", s.GPU, r.Note(), mem.Hidden())
	}
	s.Features, s.GPUMemMiB = guest.PlasmaFeature, 4096
	r.Move(-1)
	if s.GPU != "" || s.GPUMemMiB != 0 || s.Features != "" {
		t.Errorf("off: gpu %q, memory %d, features %q", s.GPU, s.GPUMemMiB, s.Features)
	}
	r.Move(0) // space: the other
	if s.GPU != engine.GPUNative {
		t.Errorf("space: %q", s.GPU)
	}
}

// gpu memory: the default (a quarter of the host's) saved as none, GiB
// steps from it, 512 MiB at the least.
func TestGPUMemRow(t *testing.T) {
	h := gpuHost(t)
	s := Settings{Backend: engine.BackendVM, GPU: engine.GPUNative}
	r := gpuMemRow(&s, h)
	if r.Value() != "default" || r.Note() != "8 GiB, a quarter of the host's" {
		t.Fatalf("default: %q %q", r.Value(), r.Note())
	}
	if r.Move(1); s.GPUMemMiB != 9*1024 || r.Note() != "the most the GPU may take" {
		t.Errorf("→: %d %q", s.GPUMemMiB, r.Note())
	}
	if r.Move(-1); s.GPUMemMiB != 0 {
		t.Errorf("back to the default: %d", s.GPUMemMiB)
	}
	for range 20 {
		r.Move(-1)
	}
	if first, _ := r.Ends(); s.GPUMemMiB != 512 || !first {
		t.Errorf("least: %d %v", s.GPUMemMiB, first)
	}
	for range 100 {
		r.Move(1)
	}
	if _, last := r.Ends(); s.GPUMemMiB != MemCap(h) || !last {
		t.Errorf("most: %d, want %d", s.GPUMemMiB, MemCap(h))
	}
}

// Where native cannot be, the row is locked off with the reason; set
// before (a settings file), it cannot be saved. On a container it is
// hidden as arch, unless set.
func TestGPURowLocked(t *testing.T) {
	emulates(t, "")
	h := gpuHost(t)
	const why = "no AMD GPU (amdgpu), this host has renderD128 i915"
	h.NoGPU = why
	s := Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048}
	r := gpuRow(&s, h)
	if r.Locked() != why {
		t.Errorf("no GPU: locked %q", r.Locked())
	}
	s.GPU = engine.GPUNative
	if r.Locked() != "" || r.Unusable() != "gpu native: "+why+" (take gpu off)" {
		t.Errorf("no GPU, set: %q %q", r.Locked(), r.Unusable())
	}
	h.NoGPU, s.GPU, s.Arch = "", "", "arm64"
	r = gpuRow(&s, h)
	if r.Locked() != "no GPU in an emulated arm64 machine" {
		t.Errorf("arm64: locked %q", r.Locked())
	}
	s.Arch, s.Backend = "", engine.BackendContainer
	if !r.Hidden() {
		t.Error("container: shown")
	}
	s.GPU = engine.GPUNative
	if r.Hidden() || !strings.Contains(r.Unusable(), "only with backend vm") {
		t.Errorf("container, set: %v %q", r.Hidden(), r.Unusable())
	}
}

// advanced names gpu and gpu memory when set.
func TestAdvancedSummaryGPU(t *testing.T) {
	h := gpuHost(t)
	s := Proposal(Defaults(h), h)
	s.Backend = engine.BackendVM
	adv := rowNamed(Rows(&s, h), "advanced")
	s.GPU, s.GPUMemMiB = engine.GPUNative, 6144
	if v := adv.Value(); v != "2 changed · gpu native, gpu memory 6 GiB" {
		t.Errorf("%q", v)
	}
}

// desktop and desktop-gpu are two desktops: setup (save, KEY=VALUE) and
// start refuse the pair, the form locks the other with the reason.
func TestDesktopsExclusive(t *testing.T) {
	h := gpuHost(t)
	const why = "they are two desktops; take one, desktop-gpu on a GPU machine"
	s := Settings{Backend: engine.BackendVM, Distro: "cachyos", CPUs: 2, MemMiB: 2048, GPU: engine.GPUNative, Features: "desktop,desktop-gpu"}
	want := "feature desktop-gpu does not go with desktop: " + why
	if err := s.SaveMisfit(h); err == nil || err.Error() != want {
		t.Errorf("save: %v, want %q", err, want)
	}
	if err := s.FeatureMisfit(h.RequiresOf); err == nil || err.Error() != want {
		t.Errorf("start: %v", err)
	}
	s.Features = ""
	if err := s.Set(h, "features", "desktop desktop-gpu"); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("features=desktop desktop-gpu: %v", err)
	}
	for _, one := range []string{"desktop", "desktop-gpu"} {
		if err := s.Set(h, "features", one); err != nil {
			t.Errorf("%s alone: %v", one, err)
		}
	}
	var desktop, gpu ui.Row
	for _, r := range rowNamed(Rows(&s, h), "features").Sub {
		switch r.Label {
		case "desktop":
			desktop = r
		case guest.PlasmaFeature:
			gpu = r
		}
	}
	s.Features = "desktop-gpu"
	if got := desktop.Locked(); got != "not with desktop-gpu: "+why {
		t.Errorf("desktop beside desktop-gpu: %q", got)
	}
	s.Features = "desktop"
	if got := gpu.Locked(); got != "not with desktop: "+why {
		t.Errorf("desktop-gpu beside desktop: %q", got)
	}
}
