# vmchamp skill

Print the skill that teaches AI agents to use vmchamp.

## Usage

```text
Usage: vmchamp skill [--machine]

Print the Agent Skill (SKILL.md) that teaches an AI agent on this
host to use vmchamp. It matches this vmchamp.

Options:
  --machine   print vmchamp-machine, the skill for agents in a machine
  -h, --help  show this help

Examples:
  vmchamp skill
  mkdir -p ~/.claude/skills/vmchamp
  vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md
```

`vmchamp skill` prints the [Agent Skill](https://agentskills.io) `vmchamp` (a
`SKILL.md`) for an agent on this host that drives vmchamp. It covers `start
--detach`, `ssh NAME.vmchamp` and `ssh root.NAME.vmchamp`, `vmchamp unattended`
for state, logs and blocked connections, and what only you do (setup, features,
network mode and rules, rm). It tells the agent never to pass `--yes` unless you
said so. It matches this vmchamp: save it again after an upgrade.

```sh
mkdir -p ~/.claude/skills/vmchamp && vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md
```

Most other agents read `~/.agents/skills/vmchamp/SKILL.md`.

`--machine` prints the other skill, `vmchamp-machine`, for agents inside a
machine: the helpers, network modes, sudo, features and limits, and which rules
to ask you for when something is blocked. Every start puts it into the machine
at `/usr/share/vmchamp/skills/vmchamp-machine/SKILL.md` and links
`~/.agents/skills/vmchamp-machine` and `~/.claude/skills/vmchamp-machine` to it
where they are missing. Its own name keeps it apart from `vmchamp` in a machine
that drives machines of its own (the feature vmchamp).
