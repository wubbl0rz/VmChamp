// Package skill holds vmchamp's two Agent Skills (agentskills.io), the
// texts that teach AI agents to use vmchamp, embedded in the binary so
// that they always match it:
//
//   - Machine (MachineName): for an agent inside a machine, about what
//     is there (the vmchamp-* helpers, the network mode, which rules to
//     ask the user for, the limits). plan.Setup installs it in every
//     machine at every start (plan.SkillDir).
//   - Host (HostName): for an agent on the host that drives vmchamp
//     (start, ssh, unattended status, what only the user does).
//     vmchamp skill prints it.
//
// Two names, so that an agent in a machine that has the host skill too
// (the feature vmchamp) tells them apart. Both are SKILL.md files: YAML
// frontmatter with only name (the skill's dir) and description, then
// the text.
package skill

import _ "embed"

// HostName and MachineName are the skills' names, which are also their
// directories'.
const (
	HostName    = "vmchamp"
	MachineName = "vmchamp-machine"
)

// Machine is the machine skill's SKILL.md.
//
//go:embed machine/SKILL.md
var Machine string

// Host is the host skill's SKILL.md.
//
//go:embed host/SKILL.md
var Host string
