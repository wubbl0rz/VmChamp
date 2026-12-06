package main

// The downgrade guard: a machine made by a newer vmchamp (a higher
// plan.MachineRev or engine.ContainerRev than this one's) is neither
// started nor replaced by this one, which would give it older contents.

import (
	"fmt"
	"strconv"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// builtByLabel records on a machine the vmchamp that made it
// (version.String: "1.4.2", "dev-3516242ab12c"); status shows it.
const builtByLabel = "vmchamp.built-by"

// machineRevLabel records on a machine the plan.MachineRev of the
// vmchamp that made it (the hash has it too, but not readably): one of
// a higher rev is made by a newer vmchamp (madeByNewer).
const machineRevLabel = "vmchamp.machine-rev"

// madeByLabels are the labels saying which vmchamp made a new machine.
func madeByLabels() map[string]string {
	return map[string]string{builtByLabel: version.String(), machineRevLabel: strconv.Itoa(plan.MachineRev)}
}

// newerError is madeByNewer's: machine name was made by vmchamp by
// (builtByLabel, "" unknown), of machine rev rev (container rev on
// docker, kind says which), newer than this one's, own.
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

// madeByNewer is the error for machine m (of name) made by a newer
// vmchamp: its machineRevLabel above plan.MachineRev, or a container's
// engine.ContainerRevLabel above engine.ContainerRev. nil for m nil or
// one of this vmchamp's revs or older (one without the labels is of a
// vmchamp before them: older).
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
	if m.Backend == engine.BackendDocker {
		own, _ := strconv.Atoi(engine.ContainerRev)
		if r, err := strconv.Atoi(m.Labels[engine.ContainerRevLabel]); err == nil && r > own {
			e.kind, e.rev, e.own = "container", r, own
			return e
		}
	}
	return nil
}

// newerHint is newerError's fix, for status's line.
func (e *newerError) hint() string {
	if e.byIsSemver {
		return "install vmchamp " + e.by + " or newer (vmchamp self upgrade)"
	}
	return "install a newer vmchamp (vmchamp self upgrade)"
}

// detail is newerError's problem without the fix, for status's line.
func (e *newerError) detail() string {
	by := "a newer vmchamp"
	if e.by != "" {
		by = "vmchamp " + e.by
	}
	return fmt.Sprintf("made by %s (%s rev %d), this is %s: not started nor replaced by this one", by, e.kind, e.rev, e.thisVer)
}
