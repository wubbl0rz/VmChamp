// Package skill holds vmchamp's two Agent Skills (agentskills.io),
// embedded so they always match the binary:
//
//   - Machine: for an agent inside a machine; plan.Setup installs it at
//     every start.
//   - Host: for an agent on the host driving vmchamp; vmchamp skill
//     prints it.
//
// Distinct names, so a machine with the vmchamp feature can tell them
// apart.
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
