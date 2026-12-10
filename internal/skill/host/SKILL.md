---
name: vmchamp
description: On the host - drive vmchamp, the CLI that runs a per-project dev machine (a QEMU VM or a Docker/Podman container) for the project in the current directory. Use it to start or stop the project's machine, run commands in it over ssh (ssh NAME.vmchamp, ssh root.NAME.vmchamp), read its state, logs and blocked connections as JSON (vmchamp unattended status), and to suggest network rules (vmchamp filter add) or features (vmchamp features add) to the user. Not for an agent inside a vmchamp machine about that machine - that is the skill vmchamp-machine. Trigger words - vmchamp, vmchamp start, machine, dev VM, scratch machine, network mode filtered, network rules, blocked download in the machine, vmchamp features.
---

# vmchamp on the host

`vmchamp` runs one dev machine per project directory (a VM, or a
container of Docker or Podman). The project dir is `/work` in the
machine; the machine's home lives on the host too. `vmchamp --help` and
`vmchamp COMMAND --help` are the reference; the long one is the guide,
https://github.com/wubbl0rz/VmChamp/tree/master/guide (a page per
command).

The other skill: inside a machine, an agent uses `vmchamp-machine` (what
the machine has and may do). This one is for driving vmchamp; in a
machine with the feature vmchamp it drives that machine's own machines.

A machine is named after the project (`vmchamp ls` lists all). Commands
take it only as `-m NAME|DIR` (`--machine`), default: the project of the
current directory; a bare NAME or DIR is refused (`vmchamp status -m
app`, not `vmchamp status app`).
Its ssh alias is `NAME.vmchamp` (root's `root.NAME.vmchamp`, the
editors' `open.NAME.vmchamp`), never the bare name; inside the machine
the hostname is the plain NAME. Run vmchamp as the user, never with
sudo or as root: it refuses.

## Run things in the machine

    vmchamp start --detach                    # start (build if needed), no session
    ssh NAME.vmchamp 'cd /work && make test'  # run a command as the user
    ssh root.NAME.vmchamp 'cmd'               # as root (host only; a root key of vmchamp's)
    vmchamp stop                              # stop; everything stays

- `vmchamp start` ends in an interactive ssh session; `--detach` (`-d`)
  starts the machine (building it if needed), prints the ready line and
  returns. What vmchamp does never depends on a terminal: where a
  command would ask and there is none, it fails with an error that
  names the flag that answers it (`… no terminal to answer: pass
  --yes`). Plain `start` without a terminal needs `--detach`.
- Without saved settings start fails (`setup needs a terminal, or
  settings: vmchamp setup KEY=VALUE…`): the settings are the user's.
- `--yes` (`-y`) answers every question with yes. On start that means
  replacing an outdated machine (all but `/work` and the home is lost),
  rebuilding an old or newer base. Never pass `--yes` on your own, to
  any command, unless the user said so; tell the user what the command
  asked.
- `--no` (start, scratch) answers every question with no: the machine
  stays as it is and start prints the command that would change it.
  You may pass `vmchamp start --detach --no` on your own (it rebuilds
  and replaces nothing); tell the user the hints it printed.
- `ssh NAME.vmchamp` needs the machine running; otherwise it fails with
  `NAME is not running · vmchamp start -m NAME`.
- Inside the machine, `vmchamp-info --json` is the machine's own view,
  and the system log is `journalctl` there.
- `vmchamp scratch [-m NAME] --detach`: a scratch machine, no project
  and no `/work`, only its home; it stays until `vmchamp rm -m NAME`.
- Ports: `vmchamp-forward 8080` inside the machine makes a port
  reachable on the host at `http://NAME.localhost:8080`; `vmchamp
  status` lists the forwards.
- Notices: `vmchamp-notify TEXT` inside the machine shows TEXT to the
  user (the host's desktop, else the user's terminal); agents in the
  machine use it in their hooks. The user turns it off with the setting
  notify (`vmchamp setup notify=no`).
- Secrets: `vmchamp-secret NAME` inside the machine reads a secret the
  user listed (`vmchamp secret add NAME SOURCE --comment TEXT`, for the
  user to run; SOURCE is a host file, `keyring:ATTR=VALUE` for an item of
  the desktop's keyring, `rbw:ENTRY`, or `--cmd -- PROGRAM ARG...` for a
  command that prints it) once the user says yes, in a desktop notice or with
  `vmchamp secret pending` at their terminal. `vmchamp secret` lists the
  names and what is allowed now. You must never answer these requests,
  never run `vmchamp secret pending` for the user and never try to work
  around it (reading the file or the keyring yourself, a fake terminal): the answer is
  the user's alone. Tell the user a request waits, and for what.
- X11 programs of the machine on the host's display (Wayland: via
  XWayland; waypipe not covered): `ssh -X NAME.vmchamp 'xclock'` is untrusted,
  limited access to the host's display (some programs misbehave).
  `ssh -Y NAME.vmchamp` is trusted: anything in the machine, an agent included,
  can read the host's keystrokes and take screenshots. Never use `-Y`
  on your own; only the user chooses it, deliberately.

## State and logs

    vmchamp unattended status [-m NAME|DIR]  # JSON, for programs
    vmchamp unattended ls [--scratch]        # JSON: all machines
    vmchamp unattended self status           # JSON: the host's problems

`unattended status` fields: `name` (its ssh alias is NAME.vmchamp),
`state` (`none`, `running`, `stopped`; `unknown` with `error` when the
engine does not answer), `settings` (false: setup never ran),
`backend` (`vm` or `container`), `distro`, `network`, `network_timed`
(a switch for a while: `mode`, `until`, `then`), `outdated` (why the
next start would replace it; empty: current), `resize`, `newer_base`,
`ssh` (`aliases`, `user`, `port`, `config`), `paths` (on the host),
`made_by_newer` (a newer vmchamp made the machine: `fix` says what to
install).
The unattended commands only look; they never ask, lock or change
anything. All fields:
https://github.com/wubbl0rz/VmChamp/blob/master/guide/unattended.md.

`vmchamp status` is the same as text, with problems and their fixes
(exit 1 if a check fails); `vmchamp self status` checks the host.
`vmchamp logs` shows the end of each log on the host: `--console` the
machine's console (a VM's serial console; a container's output, with
systemd's boot status and failed units), `--build` the last image
build, `--bridge` host requests and what network mode filtered refused
(and by which rule); `-f` follows. `-m` more than once (or `--all`, every
machine) shows several, with `-f` their lines interleaved.

    vmchamp unattended blocked [-m NAME|DIR] # JSON: what filtered refused
    vmchamp unattended blocked --recent --since 1h --kind dns

Its `targets` have the refused `target` (a name, name:port,
address:port), `kinds`, `count`, first and last seen, `suggest` (the
rule line that would allow it), `rule`/`rule_text` if a deny rule
refused it, and for a name in a group `group` (as `@debian`) and
`group_suggest` (the rule line for the whole group); `offers` are
`*.domain` wildcards. When suggesting rules, always say first that the
easy way is the filter view: `vmchamp filter` in a terminal lists what
was blocked, and Enter on an entry allows it. Then suggest the narrowest
of those as a command (`vmchamp filter add RULE`; `vmchamp filter add`
alone lets them pick from what was blocked).

    vmchamp unattended filter [-m NAME|DIR]           # JSON: the rules
    vmchamp unattended groups [-m NAME|DIR] [@GROUP ...]  # JSON: the groups

`filter` has the `rules` (`num`, `text`, `words`, `comment`), `timed`
(`ref` as `t1`, `until`), `errors`, `warnings` and `shared_hosts`;
`groups` each group's `kind`, `source`, `include`/`exclude`, `holds`,
`hidden`/`hides`, `used_by`, and with `@GROUP` the addresses the
running machine's DNS gave for its names (`live`).

## For the user only

These change what the machine is or may do: suggest them, with the
exact command, and let the user run them.

- `vmchamp setup`: the settings form (Linux, backend, engine, sizes,
  network mode, sudo, features, ...); `vmchamp setup KEY=VALUE...` sets
  keys without it (`vmchamp setup cpus=4 memory=8G`; keys: `name distro
  backend cpus memory disk nested balloon network features mounts
  devices ssh_agent clone sudo clipboard notify git_name git_email`).
  `devices` are host USB devices (`vendor:product[:serial]`): the user
  picks them in the form, which lists them; never add one they did not
  name. Changing features,
  the Linux, the backend, the engine, sudo or clone replaces the machine
  at the next start (`/work` and the home survive, the rest of its disk
  does not). The settings are TOML files,
  `~/.config/vmchamp/projects/NAME-xxxxxxxx.toml` (`vmchamp status
  --verbose` names it); change them through setup.
- `vmchamp network [MODE] [--for DURATION]`: shows the network mode
  (only reads: you may run it); with MODE (`all`, `internet`,
  `filtered`, `closed`) changes it without questions; `--for 10m` only
  for a while (the setting stays, the machine goes back by itself).
  Between internet, all and filtered a running machine switches at
  once; to or from closed at its next start. `vmchamp setup
  network=MODE` does the same.
- Features (docker, podman, build, mise, chrome, vmchamp, the user's
  own) come only from the settings: `vmchamp features` lists them (only
  reads), `vmchamp features add docker` and `vmchamp features rm docker`
  change the project's. Nothing installs a feature inside a running
  machine: the next start replaces the machine. `vmchamp features new`,
  `edit`, `delete` and `test` are for the user's own features.
- Extra host dirs (a dotfiles repo, skills): `vmchamp mounts` lists
  them (only reads); `vmchamp mounts add ~/dotfiles` and `vmchamp mounts
  rm ~/dotfiles` change the project's, `--global` every machine's
  (`mounts` in vmchamp's config). Live and read-only, enforced on the
  host (root in the machine cannot write); each lands under
  `/vmchamp/host` at its host path. Directories only (no single files).
  `--rw` lets the machine write there: it can then change files the
  host runs later (a `.bashrc`, a skill or hook, `.git/hooks`); never
  suggest `--rw` without saying so. Dirs with keys or tokens (the home
  itself, `~/.ssh`, `~/.gnupg`, `~/.minisign`, all of `~/.claude` or
  `~/.config`, vmchamp's own dirs) warn and ask: never suggest one,
  nor `--yes` for one; that is the user's call. The next start applies
  a change (a container is replaced).
- The other way: `vmchamp mounts open ~/src ~/mnt/src` mounts a dir of
  the running machine on the host (the host's sshfs; HOST_DIR empty or
  new, outside the project); `vmchamp mounts close ~/mnt/src` unmounts
  it, stop and rm close them too. The machine serves those files: do
  not run scripts or git hooks from there.
- Network rules (mode filtered): `vmchamp filter` lists them (in a
  terminal: the filter view, a full-screen view for the user, where
  `m` switches the mode and `@` edits groups);
  `vmchamp filter add [--top|--at N] [--note TEXT] [--for DURATION] RULE`
  (a note only with --note, never a `#` in the rule),
  `vmchamp filter rm N|tN|RULE`; `vmchamp filter groups` lists the groups
  (the same for every project), `vmchamp filter groups show @debian` shows
  one. Format: `allow|deny KIND/PROTO TARGET:PORTS`, first match wins,
  nothing matched is denied. `name/https` and `name/http` check the
  name the connection carries (target: a name, `*.name`, `*` or a name
  group); `ip/tcp`, `ip/udp`, `ip/icmp` go by the address (target: a
  network with its prefix as `10.0.0.0/8`, an address group as
  `@internet`, `@lan`, `@host`, or a name: the addresses its DNS gave).
  Ports are mandatory (`443`, `8000-8100`, `@https`, `@ssh`, ...) but for
  `ip/icmp`. Examples: `allow name/https pypi.org:@https`,
  `allow ip/tcp github.com:@ssh`, `allow name/http @debian:@http`.
  `vmchamp filter test https://pypi.org` and `vmchamp filter blocked`
  only read (you may run them). Suggest the narrowest rule for what was
  blocked; never add or change rules or groups without the user's
  explicit OK, and never work around a block (other resolvers, raw IPs,
  proxies).
- `vmchamp self config`: vmchamp's own settings for every project
  (`~/.config/vmchamp/config.toml`: `user`, the machine user's name,
  `theme`, `virtiofsd_sandbox`, `mounts`). `vmchamp self config` lists them and
  `vmchamp self config user` prints one: both only read. Setting
  (`vmchamp self config user=champ`, `--unset`, `edit`) is the user's:
  another user makes every machine outdated.
- Fresh packages: `vmchamp start --recreate` makes this project's
  stopped machine anew on the newest base, its features installed anew
  (`/work`, the home and the settings stay; everything else on its disk,
  Docker's data too, is lost); it refuses a running machine (`vmchamp
  stop` first). `vmchamp self rebuild [DISTRO ...]` builds the shared
  bases anew (`vmchamp self rebuild debian`; no distro: all in use);
  each project's next start then asks.
- `vmchamp self upgrade --check` only reads (you may run it);
  `vmchamp self upgrade` replaces vmchamp with the newest signed release
  and is the user's. A vmchamp from a package (apt, dnf, the AUR) it
  leaves alone and names the package manager's command instead.
- Projects with the setting clone: `/work` is a git repo of the
  machine's own; `vmchamp pull` fetches its branches into the project as
  `NAME-ID/BRANCH` (uncommitted work as `NAME-ID/wip`), merging nothing.
- `vmchamp rm`: removes the machine, its settings, rules and home.
  `vmchamp move` (a project's directory; `move --relink` after a plain
  `mv`) and `vmchamp fork` (to another host) are experimental.
  `vmchamp self uninstall` removes everything vmchamp keeps on the host,
  `vmchamp self repair` sets up vmchamp's own parts again. Never run
  these without the user's explicit OK.

## The skill in the machine

`vmchamp skill --machine` prints `vmchamp-machine`, the skill every
machine has at `/usr/share/vmchamp/skills/vmchamp-machine/SKILL.md`
(linked from `~/.agents/skills/vmchamp-machine` and
`~/.claude/skills/vmchamp-machine` in its home).
