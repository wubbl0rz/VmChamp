package main

// Downgrade guard: a machine made by a newer vmchamp (higher plan.MachineRev
// or engine.ContainerRev) is neither started nor replaced by an older one,
// which would give it older contents.

import (
	"fmt"
	"strconv"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// builtByLabel records the vmchamp version that made a machine; status shows it.
const builtByLabel = "vmchamp.built-by"

// machineRevLabel records plan.MachineRev readably (the hash has it too).
const machineRevLabel = "vmchamp.machine-rev"

func madeByLabels() map[string]string {
	return map[string]string{builtByLabel: version.String(), machineRevLabel: strconv.Itoa(plan.MachineRev)}
}

// newerError: machine name was made by vmchamp by ("" unknown) with a higher
// rev of kind than this one's own.
type newerError struct {
	name, by   string
	kind       string
	rev, own   int
	thisVer    string
	byIsSemver bool
}

func (e *newerError) Error() string {
	if e.byIsSemver {
		return fmt.Sprintf("%s was made by vmchamp %s, this is %s: install vmchamp %s or newer", e.name, e.by, e.thisVer, e.by)
	}
	by := "a newer vmchamp"
	if e.by != "" {
		by = "vmchamp " + e.by
	}
	return fmt.Sprintf("%s was made by %s (%s rev %d, this one has %d), this is %s: install a newer vmchamp", e.name, by, e.kind, e.rev, e.own, e.thisVer)
}

// madeByNewer is an error if m was made by a newer vmchamp. A machine without
// the labels predates them, so it counts as older.
func madeByNewer(name string, m *engine.Machine) error {
	if m == nil {
		return nil
	}
	e := &newerError{name: name, by: m.Labels[builtByLabel], thisVer: version.String()}
	_, e.byIsSemver = version.Parse(e.by)
	if r, err := strconv.Atoi(m.Labels[machineRevLabel]); err == nil && r > plan.MachineRev {
		e.kind, e.rev, e.own = "machine", r, plan.MachineRev
		return e
	}
	if c := m.Caps(); c.RevLabel != "" {
		own, _ := strconv.Atoi(c.Rev)
		if r, err := strconv.Atoi(m.Labels[c.RevLabel]); err == nil && r > own {
			e.kind, e.rev, e.own = c.Noun, r, own
			return e
		}
	}
	return nil
}

func (e *newerError) hint() string {
	if e.byIsSemver {
		return "install vmchamp " + e.by + " or newer (vmchamp self upgrade)"
	}
	return "install a newer vmchamp (vmchamp self upgrade)"
}

// detail is the problem without the fix, for status's line.
func (e *newerError) detail() string {
	by := "a newer vmchamp"
	if e.by != "" {
		by = "vmchamp " + e.by
	}
	return fmt.Sprintf("made by %s (%s rev %d), this is %s: not started nor replaced by this one", by, e.kind, e.rev, e.thisVer)
}
