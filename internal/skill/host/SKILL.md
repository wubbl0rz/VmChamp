---
name: vmchamp
description: On the host - drive vmchamp, the CLI that runs a per-project dev machine (a VM, on QEMU or on macOS libkrun, or a Docker/Podman container) for the project in the current directory. Use it to start or stop the project machine, run commands in it over ssh (ssh NAME.vmchamp, ssh root.NAME.vmchamp), read its state, logs and blocked connections as JSON (vmchamp unattended status), and to suggest network rules (vmchamp filter add) or features (vmchamp features add) to the user, and to open or forward the desktop of a machine (vmchamp start --desktop, vmchamp unattended desktop). Not for an agent inside a vmchamp machine about that machine - that is the skill vmchamp-machine. Trigger words - vmchamp, vmchamp start, machine, dev VM, scratch machine, network mode filtered, network rules, blocked download in the machine, vmchamp features.
---

# vmchamp on the host

`vmchamp` runs one dev machine per project directory (a VM, or a
container of Docker or Podman). The project dir is `/work` in the
machine; the machine home lives on the host too. `vmchamp --help` and
`vmchamp COMMAND --help` are the reference; the long one is the guide:
`vmchamp help --guide` (every page at once, offline; piped it just
prints) or https://github.com/wubbl0rz/VmChamp/tree/master/guide (a page
per command).

The other skill: inside a machine, an agent uses `vmchamp-machine` (what
the machine has and may do). This one is for driving vmchamp; in a
machine with the feature vmchamp it drives the machines of that machine.

A machine is named after the project (`vmchamp ls` lists all). Commands
take it only as `-m NAME|DIR` (`--machine`), default: the project of the
current directory; a bare NAME or DIR is refused (`vmchamp status -m
app`, not `vmchamp status app`).
Its ssh alias is `NAME.vmchamp` (root's `root.NAME.vmchamp`, the
editors' `open.NAME.vmchamp`), never the bare name; in a setup under
`VMCHAMP_DIR` or another `XDG_CONFIG_HOME` it is `NAME.ID.vmchamp` (ID: 4
characters of that setup; `unattended status` lists it in `ssh.aliases`).
Inside the machine the hostname is the plain NAME. Run vmchamp as the
user, never with sudo or as root: it refuses.

## Run things in the machine

    vmchamp start -- make test                # start if needed, run it in /work
    vmchamp start --detach                    # start (build if needed), no session
    ssh NAME.vmchamp 'cd /work && make test'  # run a command as the user
    ssh root.NAME.vmchamp 'cmd'               # as root (host only; a vmchamp root key)
    vmchamp stop                              # stop; everything stays

- `vmchamp start` ends in an interactive ssh session; `--detach` (`-d`)
  starts the machine (building it if needed), prints the ready line and
  returns. What vmchamp does never depends on a terminal: where a
  command would ask and there is none, it fails with an error that
  names the flag that answers it (`no terminal to answer: …`, then
  `pass --yes`). Plain `start` without a terminal needs `--detach`.
- `vmchamp start [-m NAME|DIR] -- COMMAND [ARG...]` (scratch too) starts
  the machine if needed and runs COMMAND in `/work` through the login
  shell, no terminal needed: stdin, stdout and stderr are the command's
  (vmchamp's own lines go to stderr), its exit code is vmchamp's; 255
  means vmchamp or ssh failed before. Each word arrives as given; for
  pipes or `&&` run `sh -c '…'`. `-t` gives it a terminal.
- Without saved settings start and scratch fail (`NAME has no settings
  yet and no terminal to ask them: vmchamp start -d -y, or KEY=VALUE`):
  the settings are the user's. Ask the user for them (network mode,
  Linux, features), then give them as keys of setup:
  `vmchamp start -d network=filtered features=docker`,
  `vmchamp scratch -m NAME -d network=internet distro=fedora`. `-y`
  takes the proposal for every key not given: only when the user says
  so. A machine with settings refuses KEY=VALUE on start; `vmchamp
  setup KEY=VALUE` changes them.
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
- Inside the machine, `vmchamp-info --json` is the view of the machine itself,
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
- X11 programs of the machine on the host's display (Wayland: via
  XWayland; waypipe not covered): `ssh -X NAME.vmchamp 'xclock'` is untrusted,
  limited access to the host's display (some programs misbehave).
  `ssh -Y NAME.vmchamp` is trusted: anything in the machine, an agent included,
  can read the host's keystrokes and take screenshots. Never use `-Y`
  on your own; only the user chooses it, deliberately.
- The desktop (feature desktop; not on alma10): `vmchamp start
  --desktop` opens the machine desktop (IceWM on display `:20` in the
  machine: Xvnc, or in a Debian or Ubuntu vm on a Mac its own screen)
  in a viewer window on the host, beside the ssh session; `vmchamp start -d --desktop` only the window (no terminal
  needed); `--desktop --no-viewer` only forwards it to a socket on the
  host until Ctrl+C. Without the feature `--desktop` fails: suggest
  `vmchamp features add desktop` to the user (the next start replaces
  the machine). A CachyOS vm with `gpu=native` and the feature
  desktop-gpu shows KDE Plasma on its GPU screen instead, only in the
  viewer of vmchamp (no `--no-viewer`, no unattended desktop). For
  programs (you), with the feature desktop:

      vmchamp unattended desktop [-m NAME|DIR]  # starts it, holds the forward
      vmchamp unattended desktop --stop         # stops it in the machine

  The first prints one JSON line once the forward is up: `machine`,
  `running`, `socket` (a VNC socket on the host: `vncviewer SOCKET`),
  `display` (`:20`, for `DISPLAY=` in the machine); it holds the
  forward until SIGTERM or SIGINT. The machine must run (`vmchamp start
  -d`). To show the user something graphical, start it in the machine
  with `DISPLAY=:20` and tell them `vmchamp start --desktop` (or
  `-d --desktop`) shows it.

## State and logs

    vmchamp unattended status [-m NAME|DIR]  # JSON, for programs
    vmchamp unattended ls [--scratch]        # JSON: all machines
    vmchamp unattended self status           # JSON: the host's problems

`unattended status` fields: `name` (its ssh alias is in `ssh.aliases`),
`state` (`none`, `running`, `stopped`, or what halts it: `paused`,
`io-error`; `unknown` with `error` when the engine does not answer), `settings` (false: setup never ran),
`backend` (`vm` or `container`), `distro`, `network`,
`network_until_stop` (a switch until the machine stops: `mode` now,
`then` at its next start), `outdated` (why the
next start would replace it; empty: current), `resize`, `newer_base`,
`ssh` (`aliases`, `user`, `port`, `config`), `paths` (on the host),
`made_by_newer` (a newer vmchamp made the machine: `fix` says what to
install), `asks_open` (how many asks for network rules from the machine
wait for the user in `vmchamp filter`), `git_risky` (entries in the
project `.git`, config keys or hooks, that make git on the host run a
program and that the machine could write: show them to the user).
The unattended commands never ask; all but `unattended desktop` only
look and never lock or change anything. All fields:
https://github.com/wubbl0rz/VmChamp/blob/master/guide/unattended.md.

`vmchamp status` is the same as text, with problems and their fixes
(exit 1 if a check fails); `vmchamp self status` checks the host.
`vmchamp logs` shows the end of each log on the host: `--console` the
machine console (a VM's serial console; a container's output, with
systemd's boot status and failed units), with `--previous` a VM's boot
before the last start (after a crash), `--build` the last image build,
`--bridge` host requests and what network mode filtered refused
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
of those as a command (`vmchamp filter add RULE`; `filter add` needs
the rule, picking from what was blocked is `vmchamp filter`).

    vmchamp unattended filter [-m NAME|DIR]           # JSON: the rules
    vmchamp unattended groups [-m NAME|DIR] [@GROUP ...]  # JSON: the groups

`filter` has the `rules` (`num`, `text`, `words`, `comment`),
`errors`, `warnings` and `shared_hosts`;
`groups` each group's `kind`, `source`, `include`/`exclude`, `holds`,
`hidden`/`hides`, `used_by`, and with `@GROUP` the addresses the
DNS of the running machine gave for its names (`live`).

## For the user only

These change what the machine is or may do: suggest them, with the
exact command, and let the user run them.

- `vmchamp setup`: the settings form (Linux, backend, engine, sizes,
  network mode, sudo, features, logins, ..., and the custom setup: the user's
  script with `run_layer`, as root into the machine, and `run_user`, as
  the user at the first start; `vmchamp logs --custom` shows its output);
  `vmchamp setup KEY=VALUE...` sets keys without it (`vmchamp setup
  cpus=4 memory=8G`; keys: `name distro
  backend arch cpus memory disk nested balloon network features mounts
  devices gpu gpu_memory clone sudo clipboard notify auth ssh_keys git_name
  git_email`; `auth` and `ssh_keys` are the user's opt-in, never set
  them for them: `claude` the experimental login of
  `vmchamp auth claude login`, `codex` the same for OpenAI's Codex
  (`vmchamp auth codex login`), `ssh` chosen keys of the vmchamp ssh
  agent, `vmchamp auth ssh add`).
  `devices` are host USB devices (`vendor:product[:serial]`): the user
  picks them in the form, which lists them; never add one they did not
  name. `gpu=native` (AMD hosts, experimental) gives a vm the host's GPU;
  only the user decides it. Changing features,
  the Linux, the backend, the engine, sudo or clone replaces the machine
  at the next start (`/work` and the home survive, the rest of its disk
  does not). The settings are TOML files,
  `~/.config/vmchamp/projects/NAME-xxxxxxxx.toml` (`vmchamp status
  --verbose` names it); change them through setup.
- Templates: `vmchamp setup --save NAME` keeps the settings and network
  rules of the project (not its mounts, devices, keys or custom setup) as
  `~/.config/vmchamp/templates/NAME.toml`; `--from NAME` (setup, start,
  scratch) starts a project from it: in the form, or with `-y` or KEY=VALUE
  without. `gpu-desktop` is built in. `vmchamp setup --from` alone lists
  them (exit 2, only reads).
  The rules of a template open the network: which one to take is the user's.
- The network mode (`all`, `internet`, `filtered`, `closed`):
  `vmchamp status` shows it (only reads: you may run it); `vmchamp setup
  network=MODE` changes it without questions. Between internet, all
  and filtered a running machine switches at once; to or from closed
  at its next start. `network=internet-until-stop` (or
  `all-until-stop`) switches the running machine (not from closed)
  only until it stops; the setting stays.
- Features (docker, podman, build, mise, chrome, nix, desktop, desktop-gpu, vmchamp, the user's
  own) come only from the settings: `vmchamp features` lists them (only
  reads), `vmchamp features add docker` and `vmchamp features rm docker`
  change those of the project. Nothing installs a feature inside a
  running machine: the next start replaces the machine. `vmchamp
  features new`, `edit`, `delete` and `test` are for the user's own
  features.
- Extra host dirs (a dotfiles repo, skills): `vmchamp mounts` lists
  them (only reads); `vmchamp mounts add ~/dotfiles` and `vmchamp mounts
  rm ~/dotfiles` change those of the project, `--global` those of every
  machine (`mounts` in the vmchamp config). Live and read-only, enforced
  on the host (root in the machine cannot write); each lands under
  `/vmchamp/host` at its host path. Directories only (no single files).
  `--rw` lets the machine write there: it can then change files the
  host runs later (a `.bashrc`, a skill or hook, `.git/hooks`); never
  suggest `--rw` without saying so. Dirs with keys or tokens (the home
  itself, `~/.ssh`, `~/.gnupg`, `~/.minisign`, all of `~/.claude` or
  `~/.config`, the vmchamp dirs) warn and ask: never suggest one,
  nor `--yes` for one; that is the user's call. The next start applies
  a change (a container is replaced).
- The other way: `vmchamp mounts open /home/champ/build ~/mnt/build` mounts a dir of
  the running machine on the host (the host's sshfs, on a Mac its NFS client; HOST_DIR empty or
  new, outside the project); `vmchamp mounts close ~/mnt/build` unmounts
  it, stop and rm close them too. The machine serves those files: do
  not run scripts or git hooks from there.
- Network rules (mode filtered): `vmchamp filter` lists them (in a
  terminal: the filter view, a full-screen view for the user that
  shows the network mode, where `@` edits groups);
  `vmchamp filter add [--top|--at N] [--note TEXT] RULE`
  (a note only with --note, never a `#` in the rule),
  `vmchamp filter rm N|RULE`; `vmchamp filter groups` lists the groups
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
  `vmchamp filter test https://pypi.org` and `vmchamp unattended blocked`
  only read (you may run them). Suggest the narrowest rule for what was
  blocked; never add or change rules or groups without the user's
  explicit OK, and never work around a block (other resolvers, raw IPs,
  proxies).
- Asks from the machine: an agent in the machine may ask for a narrow
  rule (`vmchamp-info filter ask`, names and name groups only). No
  notice is sent (the agent tells the user itself);
  `vmchamp status` and `vmchamp ls` show the open asks (up to 10 at
  once, "3 asks open"). Only the user decides, in the filter view: the
  asks are on top of what was blocked, each with the agent's why marked
  as the agent's; Enter allows one until the machine stops (the rule's
  note `asked by NAME · until stop`, taken out again at the stop) or
  always (`asked by NAME`), d denies (not asked again for 5 minutes), A
  allows all after a confirmation listing each; one Ctrl+S saves all.
  Never decide an ask for the user, and never add its rule yourself
  without their explicit OK.
- The Claude Code login reused in machines (experimental): `vmchamp auth`
  only reads (you may run it; it never shows the token): the login
  machine, until when the token holds, when the sign-in ends, and per
  machine with `auth = ["claude"]` whether it has the current token.
  `vmchamp auth claude status` is the user's: it starts the login machine
  and makes one small real request (about 600 tokens of their plan), and
  a login it finds ended is taken out of the machines. `vmchamp auth
  claude login|refresh|logout` and `vmchamp auth add|rm -m NAME claude`
  are the user's too. The login machine `vmchamp-auth` belongs to
  vmchamp: no command reaches it (start, stop, setup, rm and the others
  refuse it), it has no ssh entry and `vmchamp ls` does not list it;
  `vmchamp logs --auth` shows its logs. It is stopped most of the time and
  starts by itself for a few minutes to renew the token: `stopped` is no
  problem to fix. Only `vmchamp self repair` (the user's) removes it.
  The builder vm `vmchamp-builder` is vmchamp's too (`vmchamp logs
  --builder`); no project may be named `vmchamp-builder`, `vmchamp-auth`
  or, in the default setup, `builder`.
  The login is kept only by Claude Code, in the home of the login machine
  (a dir on the host, `~/.local/share/vmchamp/auth/machine/home/`); vmchamp reads
  the access token there and keeps no copy. Never read, copy or print
  `.claude/.credentials.json` there or in a machine: it holds the refresh
  token. Nothing is to redo after a host reboot.
  Claude Code in a machine says its login expired: suggest `vmchamp auth
  claude refresh`; the sign-in ended: `vmchamp auth claude login`.
- The Codex login reused in machines (experimental, `auth = ["codex"]`):
  the same login machine and the same rules for you. `vmchamp auth`
  shows it too and only reads. `vmchamp auth codex
  status|login|refresh|logout` and `vmchamp auth add|rm -m NAME codex`
  are the user's: `status` starts the login machine and asks Codex there
  (no model request), `logout` or a revoke anywhere ends the login in all
  machines. vmchamp renews the token about once a day by itself. Never
  read, copy or print `.codex/auth.json` in the home of the login machine
  (it holds the refresh token) or in a machine. A machine in network mode
  `filtered` needs `allow name/https @codex-run:@https` for it (the
  user's rule). Codex in a machine says it is logged out: suggest
  `vmchamp auth`, then `vmchamp auth codex login` if the login ended.
- The vmchamp ssh agent (`auth = ["ssh"]`, `ssh_keys`): `vmchamp auth ssh`
  (its status) only reads: the keys by name and fingerprint, loaded or
  not, and the machines that have them. `vmchamp auth ssh
  add|rm|load|unload` are the user's: they decide which machine may use
  which key. A key with `:confirm` asks the user on the host's desktop
  before each use; they answer in the machine with `vmchamp-confirm` and
  the two code words of the notification. Never type `vmchamp-confirm`
  into a machine yourself (`ssh NAME.vmchamp vmchamp-confirm ...`), and
  never pass the words on: tell the user a command waits for them. After
  a host reboot the keys are not loaded: `vmchamp start` of a machine
  that has them asks for passphrases, and without a terminal it stops
  with an error naming `vmchamp auth ssh load`. That command is the
  user's.
- `vmchamp self config`: the vmchamp settings for every project
  (`~/.config/vmchamp/config.toml`: `user`, the machine user's name,
  `theme`, `virtiofsd_sandbox`, `mounts`). `vmchamp self config` lists them and
  `vmchamp self config user` prints one: both only read. Setting
  (`vmchamp self config user=champ`, `--unset`, `edit`) is the user's:
  another user makes every machine outdated.
- Fresh packages: `vmchamp start --recreate` makes the stopped
  machine of this project anew on the newest base, its features
  installed anew (`/work`, the home and the settings stay; everything
  else on its disk, Docker's data too, is lost); it refuses a running
  machine (`vmchamp stop` first). `vmchamp self rebuild [DISTRO ...]`
  builds the shared bases anew (`vmchamp self rebuild debian`; no
  distro: all in use); the next start of each project then asks.
- `vmchamp self upgrade --check` only reads (you may run it);
  `vmchamp self upgrade` replaces vmchamp with the newest signed release
  and is the user's. A vmchamp from a package (apt, dnf, the AUR) it
  leaves alone and names the package manager's command instead.
- Projects with the setting clone: `/work` is a git repo of the
  machine itself; `vmchamp pull` fetches its branches into the project as
  `NAME-ID/BRANCH` (uncommitted work as `NAME-ID/wip`), merging nothing.
- `vmchamp rm`: removes the machine, its settings, rules and home.
  `vmchamp move` (the directory of a project; `move --relink` after a plain
  `mv`) and `vmchamp fork` (`fork DIR` copies a project beside it, `fork
  HOST:DIR` to another host, `--name NEW` names the copy; `--save FILE`
  exports it to a file, which holds its ssh keys and tokens unencrypted,
  `--from FILE [DIR]` imports it) are experimental.
  `vmchamp self uninstall` removes everything vmchamp keeps on the host,
  `vmchamp self repair` sets up the vmchamp parts again. Never run
  these without the user's explicit OK.

## The skill in the machine

`vmchamp skill --machine` prints `vmchamp-machine`, the skill every
machine has at `/usr/share/vmchamp/skills/vmchamp-machine/SKILL.md`
(linked from `~/.agents/skills/vmchamp-machine` and
`~/.claude/skills/vmchamp-machine` in its home).
