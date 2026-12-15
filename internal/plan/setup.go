package plan

import "github.com/wubbl0rz/VmChamp/internal/project"

// SetupLabel names the setup (project.SetupID) a machine or an image
// belongs to: setup-<12 hex digits>. The default setup's have none.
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
