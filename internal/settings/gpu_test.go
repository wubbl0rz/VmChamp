package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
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
