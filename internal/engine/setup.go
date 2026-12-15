package engine

import (
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// SetupLabel names the setup (project.SetupID) a machine belongs to, as
// its ssh entries' subdir and AuthDir do: setup-<12 hex digits>. The
// default setup's machines have none. One engine and one user's runtime
// dir hold the machines of every setup of that user (VMCHAMP_DIR, a
// test's): each lists, starts, stops and removes only its own (OwnSetup),
// and their names differ too (project.Project.VM), so each can have a
// machine of the same name, such as the login machine auth.
const SetupLabel = "vmchamp.setup"

// setupValuePrefix starts SetupLabel's value (runcfg's setupPrefix).
const setupValuePrefix = "setup-"

// SetupValue is SetupLabel's value for this run's setup, "" for the
// default one.
func SetupValue() string {
	if id := project.SetupID(); id != "" {
		return setupValuePrefix + id
	}
	return ""
}

// OwnSetup tells whether a machine with labels belongs to this run's
// setup. A machine without SetupLabel is the default setup's.
func OwnSetup(labels map[string]string) bool { return labels[SetupLabel] == SetupValue() }

// MarkSetup sets SetupLabel in labels for this run's setup; a value the
// caller put there never counts.
func MarkSetup(labels map[string]string) {
	delete(labels, SetupLabel)
	if v := SetupValue(); v != "" {
		labels[SetupLabel] = v
	}
}
