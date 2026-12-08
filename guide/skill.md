# vmchamp skill

Print the skill that teaches AI agents to use vmchamp.

## Usage

```text
Usage: vmchamp skill [--machine]

Print the Agent Skill (SKILL.md) that teaches an AI agent on this
host to use vmchamp. It matches this vmchamp.

Options:
  --machine   print the skill for agents inside a machine
  -h, --help  show this help

Examples:
  vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md
  vmchamp skill --machine
```

`vmchamp skill` prints an [Agent Skill](https://agentskills.io) (a `SKILL.md`)
for an agent on this host. It covers start, `ssh NAME.vmchamp` and
`ssh root.NAME.vmchamp`, stop and `vmchamp unattended status`, and what only you do (setup, features, network
rules, rm). It matches this vmchamp: save it again after an upgrade.

```sh
mkdir -p ~/.claude/skills/vmchamp && vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md
```

Most other agents read `~/.agents/skills/vmchamp/SKILL.md`.

`--machine` prints the skill for agents inside a machine: the helpers, network
modes, sudo, features and limits, and which rules to ask you for when something
is blocked. Every start puts it into the machine at
`/usr/share/vmchamp/skills/vmchamp/SKILL.md` and links `~/.agents/skills/vmchamp`
and `~/.claude/skills/vmchamp` to it where they are missing.
