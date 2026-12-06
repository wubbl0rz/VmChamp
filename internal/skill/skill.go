// Package skill holds vmchamp's two Agent Skills (agentskills.io), the
// texts that teach AI agents to use vmchamp, embedded in the binary so
// that they always match it:
//
//   - Machine: for an agent inside a machine, about what is there (the
//     vmchamp-* helpers, the network mode, which rules to ask the human
//     for, the limits). plan.Setup installs it in every machine at every
//     start (plan.SkillDir).
//   - Host: for an agent on the host that drives vmchamp (start, ssh,
//     unattended status, what only the human does). vmchamp skill
//     prints it.
//
// Both are SKILL.md files: YAML frontmatter with only name (Name, the
// skill's dir) and description, then the text.
package skill

import _ "embed"

// Name is the skills' name, which is also their directory's.
const Name = "vmchamp"

// Machine is the machine skill's SKILL.md.
//
//go:embed machine/SKILL.md
var Machine string

// Host is the host skill's SKILL.md.
//
//go:embed host/SKILL.md
var Host string
