package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// emulates makes this host emulate arm64 (why "" ) or not (why its reason).
func emulates(t *testing.T, why string) {
	t.Helper()
	oldVM, oldArch := emulatedVM, hostArch
	emulatedVM = func(a string) string {
		if a == "amd64" {
			return ""
		}
		return why
	}
	hostArch = "amd64"
	t.Cleanup(func() { emulatedVM, hostArch = oldVM, oldArch })
}

func TestParseArch(t *testing.T) {
	emulates(t, "")
	for v, want := range map[string]string{"amd64": "", "x86_64": "", "arm64": "arm64", "AArch64": "arm64", " arm64 ": "arm64"} {
		if got, err := parseArch(v); err != nil || got != want {
			t.Errorf("parseArch(%q) = %q, %v; want %q", v, got, err, want)
		}
	}
	if _, err := parseArch("riscv64"); err == nil || !strings.Contains(err.Error(), "amd64, arm64") {
		t.Errorf("riscv64: %v", err)
	}
}

// arch = "arm64" is saved and read back; the host's arch is not written.
// An emulated machine is a vm without GPU of a Linux with an arm64 image.
func TestArchSetting(t *testing.T) {
	emulates(t, "")
	old := canVM
	canVM = func() bool { return true }
	t.Cleanup(func() { canVM = old })
	vm := "backend = \"vm\"\ncpus = 2\nmemory = 2048\n"
	s, err := Parse([]byte(vm + "arch = \"arm64\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Emulated() || s.MachineArch() != "arm64" || s.Image().Arch != "arm64" {
		t.Errorf("arm64: %q %v %q", s.MachineArch(), s.Emulated(), s.Image().Arch)
	}
	if !strings.Contains(string(s.Format("/p")), "arch = \"arm64\"\n") {
		t.Errorf("not saved:\n%s", s.Format("/p"))
	}
	if s, err := Parse([]byte(vm + "arch = \"amd64\"\n")); err != nil || s.Arch != "" || strings.Contains(string(s.Format("/p")), "arch") {
		t.Errorf("amd64: %+v, %v", s, err)
	}
	for _, c := range []struct{ file, want string }{
		{"backend = \"container\"\narch = \"arm64\"\n", "only with backend vm"},
		{vm + "arch = \"arm64\"\ngpu = \"native\"\n", ""}, // gpu: refused by noGPU or ArchMisfit
		{vm + "arch = \"arm64\"\ndistro = \"arch\"\n", "arch has no image for arm64"},
		{vm + "arch = \"sparc\"\n", "is not an architecture"},
	} {
		if _, err := Parse([]byte(c.file)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.file, err, c.want)
		}
	}
	s.GPU = engine.GPUNative
	if err := s.ArchMisfit(); err == nil || !strings.Contains(err.Error(), "no gpu") {
		t.Errorf("gpu: %v", err)
	}
	if _, err := Parse([]byte(vm + "arch = \"arm64\"\nnested = true\n")); err == nil || !strings.Contains(err.Error(), "no nested") {
		t.Errorf("nested: %v", err)
	}
}

// The nested row on an emulated machine: locked while off; on (set
// before arm64) it cannot be saved until turned off.
func TestNestedRowEmulated(t *testing.T) {
	emulates(t, "")
	s := Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048}
	r := nestedRow(&s, Host{VMs: true})
	if r.Locked() != "" || r.Unusable() != "" {
		t.Fatalf("amd64: %q %q", r.Locked(), r.Unusable())
	}
	s.Arch = "arm64"
	if !strings.Contains(r.Locked(), "no KVM") || r.Unusable() != "" {
		t.Errorf("arm64 off: %q %q", r.Locked(), r.Unusable())
	}
	s.Nested = true
	if r.Locked() != "" || !strings.Contains(r.Unusable(), "no nested") {
		t.Errorf("arm64 on: %q %q", r.Locked(), r.Unusable())
	}
	if err := s.ArchMisfit(); err == nil || !strings.Contains(err.Error(), "no nested") {
		t.Errorf("misfit: %v", err)
	}
	r.Move(0)
	if s.Nested || r.Locked() == "" {
		t.Errorf("not off: %v", s.Nested)
	}
}

// Without the emulator built in, arch = "arm64" is refused with why.
func TestArchNoEmulator(t *testing.T) {
	emulates(t, "this vmchamp has no emulator for arm64 built in")
	old := canVM
	canVM = func() bool { return true }
	t.Cleanup(func() { canVM = old })
	_, err := Parse([]byte("backend = \"vm\"\ncpus = 2\nmemory = 2048\narch = \"arm64\"\n"))
	if err == nil || !strings.Contains(err.Error(), "line 4: arch: arch arm64: this vmchamp has no emulator") {
		t.Errorf("%v", err)
	}
	h := Host{VMs: true, NoEmulation: noEmulation()}
	s := Settings{Backend: engine.BackendVM}
	r := archRow(&s, h)
	if r.Locked == nil || !strings.Contains(r.Locked(), "no emulator") {
		t.Error("the arch row is not locked without an emulator")
	}
}

// The form's row: ← → switch between the host's arch and arm64; arm64 on
// a container cannot be saved.
func TestArchRow(t *testing.T) {
	emulates(t, "")
	s := Settings{Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048}
	r := archRow(&s, Host{VMs: true})
	if r.Value() != "amd64" || r.Locked != nil {
		t.Fatalf("value %q", r.Value())
	}
	r.Move(1)
	if s.Arch != "arm64" || !strings.Contains(r.Note(), "emulated") || r.Unusable() != "" {
		t.Errorf("arm64: %q %q %q", s.Arch, r.Note(), r.Unusable())
	}
	s.Backend = engine.BackendContainer
	if !strings.Contains(r.Unusable(), "only with backend vm") || r.Hidden() {
		t.Errorf("container: %q", r.Unusable())
	}
	r.Move(-1)
	if s.Arch != "" || !r.Hidden() {
		t.Errorf("back: %q", s.Arch)
	}
}

// The guide says the same number as the form and status.
func TestEmulatedSlowerInGuide(t *testing.T) {
	b, err := os.ReadFile("../../guide/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), EmulatedSlower) {
		t.Errorf("guide/setup.md does not say %q", EmulatedSlower)
	}
}
