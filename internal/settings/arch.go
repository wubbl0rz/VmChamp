package settings

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The setting arch: the machine's architecture, a GOARCH of plan.Arches. The
// host's is the default, saved as none (""); another is emulated
// (engine.Emulated), experimental, for testing arm64 builds.

// emulatedVM is engine.EmulatedVMReason; a var for tests.
var emulatedVM = engine.EmulatedVMReason

// MachineArch is the GOARCH of s's machine: Arch, else the host's.
func (s *Settings) MachineArch() string {
	if s.Arch == "" {
		return hostArch
	}
	return s.Arch
}

// Emulated tells whether s's machine has another arch than the host.
func (s *Settings) Emulated() bool { return s.MachineArch() != hostArch }

// parseArch reads a value of arch: one of plan.Arches; the host's is "".
func parseArch(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "x86_64", "x86-64":
		v = "amd64"
	case "aarch64":
		v = "arm64"
	}
	if !slices.Contains(plan.Arches, v) {
		return "", fmt.Errorf("%q is not an architecture: %s", v, strings.Join(plan.Arches, ", "))
	}
	if v == hostArch {
		return "", nil
	}
	return v, nil
}

// ArchMisfit says why s's arch cannot be with the rest of s here, nil if
// it can: an emulated machine is a vm, with no GPU, of a Linux that has
// an image for the arch, and this vmchamp must have the emulator.
func (s *Settings) ArchMisfit() error {
	if !s.Emulated() {
		return nil
	}
	a := s.MachineArch()
	if engine.CapsOf(s.Backend).Kind != engine.KindVM {
		return fmt.Errorf("arch %s: only with backend %s (emulated; a container of %s would need qemu-user in binfmt_misc on the host, which vmchamp does not set up)", a, engine.BackendVM, a)
	}
	if why := emulatedVM(a); why != "" {
		return fmt.Errorf("arch %s: %s", a, why)
	}
	if s.GPU != "" {
		return fmt.Errorf("arch %s: no gpu: an emulated vm gets no GPU of the host (take gpu off)", a)
	}
	if s.Nested {
		return fmt.Errorf("arch %s: %s", a, nestedEmulatedWhy(a))
	}
	if err := s.Linux().ArchError(a); err != nil {
		return fmt.Errorf("arch %s: %v", a, err)
	}
	return nil
}

// nestedEmulatedWhy is why an emulated machine of arch a has no nested.
func nestedEmulatedWhy(a string) string {
	return "no nested: an emulated " + a + " vm has no KVM inside (take nested off)"
}

// EmulatedSlower is how much slower an emulated machine is at CPU work, as
// measured on an AMD host (guide/setup.md says it too).
const EmulatedSlower = "20-30x slower"

// archNote is the form's note of the arch row.
func (s *Settings) archNote() string {
	if s.Emulated() {
		return "emulated, " + EmulatedSlower + ": for testing builds"
	}
	return "the host's"
}

// archRow is the form's arch row (advanced): the host's arch, or one it
// emulates; locked where none is emulated (the reason), unusable with a
// backend, GPU or Linux that does not go with it.
func archRow(s *Settings, h Host) ui.Row {
	as := []string{hostArch}
	for _, a := range plan.Arches {
		if a != hostArch {
			as = append(as, a)
		}
	}
	idx := func() int { return slices.Index(as, s.MachineArch()) }
	r := ui.Row{
		Label: "arch", Value: s.MachineArch,
		Note:   s.archNote,
		Values: func() []string { return as },
		Move: func(d int) {
			a := as[stop(idx(), d, len(as))]
			s.Arch = ""
			if a != hostArch {
				s.Arch = a
			}
		},
		Ends: func() (bool, bool) { return at(idx(), len(as)) },
		Unusable: func() string {
			if err := s.ArchMisfit(); err != nil {
				return err.Error()
			}
			return ""
		},
		// A container has the engine's arch; one set before stays shown.
		Hidden: func() bool { return engine.CapsOf(s.Backend).Kind != engine.KindVM && !s.Emulated() },
	}
	if why := h.NoEmulation; why != "" && !s.Emulated() {
		r.Locked = func() string { return "only " + hostArch + " here: " + why }
	}
	return r
}

// noEmulation is why this host runs no emulated machine (Host.NoEmulation),
// "" if it runs one: the first arch it does not emulate.
func noEmulation() string {
	for _, a := range plan.Arches {
		if a != runtime.GOARCH {
			if why := emulatedVM(a); why != "" {
				return why
			}
		}
	}
	return ""
}
