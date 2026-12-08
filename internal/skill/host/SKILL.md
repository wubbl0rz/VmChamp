---
name: vmchamp
description: Drive vmchamp on the host - the CLI that runs a per-project dev machine (a QEMU VM or a docker/podman container) for the project in the current directory. Use it to start or stop the project's machine, run commands in it over ssh (ssh NAME.vmchamp, ssh root.NAME.vmchamp), read its state as JSON (vmchamp unattended status), read its logs, and to suggest network rules (vmchamp filter) or features (vmchamp features add) to the human. Trigger words - vmchamp, vmchamp start, vmchamp ssh, machine, dev VM, network mode filtered, network rules, blocked download in the machine, vmchamp features.
---

# vmchamp on the host

`vmchamp` runs one dev machine per project directory (a VM, or a
container of Docker or Podman). The project dir is `/work` in the
machine; the machine's home lives on the host too. `vmchamp --help` and
`vmchamp <command> --help` are the reference.

A machine is named after the project (`vmchamp ls` lists all). Commands
take `[name | dir]`, default: the project of the current directory.
Its ssh alias is `NAME.vmchamp` (root's `root.NAME.vmchamp`), never the
bare name; inside the machine the hostname is the plain NAME.
Run vmchamp as the user, never with sudo or as root: it refuses.

## Run things in the machine

    vmchamp start --detach                    # start (build if needed), no session
    ssh NAME.vmchamp 'cd /work && make test'  # run a command as the user
    ssh root.NAME.vmchamp 'cmd'               # as root (host only; a root key of vmchamp's)
    vmchamp stop                              # stop; everything stays

- `vmchamp start` ends in an interactive ssh session; `--detach` (`-d`)
  starts the machine without one, and without a terminal start refuses
  to run without it. Without a terminal start never picks an answer
  itself: with no saved settings it fails (the human runs `vmchamp
  setup` first); where it would ask (an outdated stopped machine, an
  old or newer base image) it fails and names `--yes`. `--yes` replaces
  the machine (all but `/work` and the home is lost): never pass it on
  your own; tell the human what start asked.
- `ssh NAME.vmchamp` needs the machine running; it fails with a hint otherwise.
- Inside the machine, `vmchamp-info --json` is the machine's own view.
- X11 programs of the machine on the host's display (Wayland: via
  XWayland; waypipe not covered): `ssh -X NAME.vmchamp 'xclock'` is untrusted,
  limited access to the host's display (some programs misbehave).
  `ssh -Y NAME.vmchamp` is trusted: anything in the machine, an agent included,
  can read the host's keystrokes and take screenshots. Never use `-Y`
  on your own; only the human chooses it, deliberately.

## State

    vmchamp unattended status [name | dir]   # JSON, for programs
    vmchamp unattended ls [--scratch]        # JSON: all machines

Fields: `name` (its ssh alias is NAME.vmchamp), `state` (`none`,
`running`, `stopped`), `settings` (false: setup never ran), `backend`,
`distro`, `network`,
`outdated` (why the next start would replace it; empty: current),
`resize`, `ssh` (`aliases`, `user`, `port`, `config`), `paths` (on the
host). It only looks; it never asks, locks or changes anything.

`vmchamp status` is the same for humans, plus problems on the host.
`vmchamp logs` shows the logs; `vmchamp logs --bridge` has the network
helper's denials (what network mode filtered refused, and by which rule).

    vmchamp unattended blocked [name | dir]  # JSON: what filtered refused

Its `targets` have the refused `target` (a name, name:port,
address:port), `kinds`, `count`, `first`/`last` seen, `suggest` (the
rule line that would allow it), `rule`/`rule_text` if a deny rule
refused it, and for a name in a group `group` (as `@debian`) and
`group_suggest` (the rule line for the whole group); `offers` are
`*.domain` wildcards. Suggest the narrowest of those to the human (`vmchamp filter add <line>`; in a
terminal `vmchamp filter add` alone lets them pick).

    vmchamp unattended filter [name | dir]           # JSON: the rules
    vmchamp unattended groups [@group ...] [name | dir]  # JSON: the groups

`filter` has the `rules` (`num`, `text`, `words`, `comment`), `timed`
(`ref` as `t1`, `until`), `errors`, `warnings` and `shared_hosts`;
`groups` each group's `kind`, `source`, `include`/`exclude`, `holds`,
`hidden`/`hides`, `used_by`, and with `@group` the addresses the
running machine's netd gave for its names (`live`). `vmchamp unattended
<command> --help` says what each command prints; all fields are in
https://github.com/wubbl0rz/VmChamp/blob/master/guide/unattended.md.

## For the human only

These ask questions or change what the machine may do: suggest them,
with the exact command, and let the human run them.

- `vmchamp setup`: interactive settings (Linux, backend, sizes, network
  mode, sudo, features); `vmchamp setup KEY=VALUE…` sets keys without
  questions (`vmchamp setup cpus=4 features=docker,mise`). Changing
  features, the Linux, the backend or sudo replaces the machine on the next start (`/work` and the home
  survive, the rest of its disk does not). A new network mode between
  internet, all and filtered applies to a running machine at once; to
  or from closed at its next start.
- `vmchamp network [MODE] [--for DURATION]`: shows the network mode;
  with MODE changes it without questions; `--for 10m` only for a while
  (the setting stays, the machine goes back by itself).
- `vmchamp self config`: vmchamp's own settings for every project
  (`~/.config/vmchamp/config.toml`; `user`, the machine user's name,
  and more). `vmchamp self config` lists them and
  `vmchamp self config <key>` prints one: both
  only read. Setting one (`vmchamp self config user=NAME`, `--unset`, `edit`)
  is the human's: another user makes every machine outdated.
- Features (docker, podman, build, mise, own ones) come only from the
  settings: `vmchamp features` lists them, `vmchamp features add|rm NAME`
  changes the project's (or `vmchamp setup`). Nothing installs a feature
  inside a running machine: the next start replaces the machine.
- Network rules (mode filtered): `vmchamp filter` lists them, numbered
  and explained; `vmchamp filter add [--top|--at N] [--note "why"] <rule>`
  (a note only with --note, never a `#` in the rule),
  `vmchamp filter rm <N|rule>`; groups: `vmchamp filter groups` lists
  them (the same for every project: your own are global, a rules file
  has none), `vmchamp filter groups show @name` shows one.
  Groups are made and changed only in the filter view (`vmchamp filter`
  or `vmchamp filter groups` in a terminal, `@` there), a full-screen
  view for the human. Format:
  `allow|deny <kind>/<proto> <target>:<ports>`, first match wins,
  nothing matched is denied. `name/https` and `name/http` check the
  name the connection carries (target: a name, `*.name`, `*` or a name
  group); `ip/tcp`, `ip/udp`, `ip/icmp` go by the address (target: a
  network with its prefix as `10.0.0.0/8`, an address group as
  `@internet`, `@lan`, `@host`, or a name: the addresses its DNS gave).
  Ports are mandatory (`443`, `8000-8100`, `@https`, `@ssh`, ...) but for
  `ip/icmp`. Examples: `allow name/https pypi.org:@https`,
  `allow ip/tcp github.com:@ssh`, `allow name/http @debian:@http`.
  `vmchamp filter test <url|host:port>` says which rule decides, and
  only reads (you may run it). Suggest the narrowest rule for what was
  blocked; never add or change rules or groups without the human's
  explicit OK, and never work around a block (other resolvers, raw IPs,
  proxies).
- Fresh packages: `vmchamp start --recreate` makes this project's
  stopped machine anew on the newest base, its features installed anew
  (`/work`, the home and the settings stay; everything else on its disk,
  Docker's data too, is lost); it refuses a running machine (`vmchamp
  stop` first). `vmchamp self rebuild [distro ...]` builds the shared
  bases anew (`vmchamp self rebuild debian`; no distro: all a project
  uses); each project's next start then asks. Suggest them; never run
  them without an explicit OK.
- `vmchamp rm`: removes the machine, its settings and its home. Never
  without the human's explicit OK.

## Text for agents in the machine

`vmchamp skill --machine` prints the skill every machine has at
`/usr/share/vmchamp/skills/vmchamp/SKILL.md` (linked from
`~/.agents/skills/vmchamp` and `~/.claude/skills/vmchamp` in its home).
