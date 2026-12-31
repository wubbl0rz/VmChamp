# vmchamp unattended

Get JSON for scripts, CI and AI agents: these commands never ask, and only `desktop`
changes something.

## Usage

```text
Usage: vmchamp unattended COMMAND [options]

Print JSON for agents, scripts and CI. These never ask; only desktop
changes something (it starts the machine desktop).

Commands:
  status       print the project machine
  ls           print all machines
  blocked      print what mode filtered refused
  groups       print the groups network rules can use
  filter       print the network rules
  self status  print vmchamp self status
  desktop      forward the machine desktop, print its socket

Options:
  -h, --help  show this help

Examples:
  vmchamp unattended status
  vmchamp unattended blocked --recent
  vmchamp unattended self status
```

### Use it

Run one of these commands and parse the JSON. They never ask, also in a
terminal. Use `vmchamp start`, `filter` and `status` when a person is at the
terminal.

```sh
vmchamp unattended status
vmchamp unattended ls --scratch
vmchamp unattended blocked --recent --since 1h
vmchamp unattended groups @debian
vmchamp unattended filter
vmchamp unattended self status
```

Inside a machine, `vmchamp-info --json` is the view of the machine itself.

## vmchamp unattended status

```text
Usage: vmchamp unattended status [-m NAME|DIR]

Print the project machine as JSON, as seen from the host.
Read-only; takes no lock.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp unattended status
  vmchamp unattended status -m myapp
```

The project machine, seen from the host.

- `name`, `machine` (`vmchamp-NAME`; in another setup `vmchamp-ID-NAME`,
  see [start](start.md)), `dir` (none for a scratch machine),
  `scratch`, `settings` (whether it has settings), `backend`, `distro`
- `state`: `none`, `running` or `stopped`; what halts a machine that is
  neither (`paused`, `io-error`: the disk of the host is full, …);
  `unknown` if the engine of a container machine does not answer
- `error` (only with state `unknown`): `engine`, `message`, `hint`
- `outdated`: what makes it outdated, empty if current
- `resize`: what the next start resizes
- `newer_base`: a newer base is ready; `newer_base_snoozed`
- `template`: the template the settings started from, if any
- `network`: the mode; `network_until_stop` while a switch until the machine
  stops is in force (`vmchamp setup network=internet-until-stop`): `mode` now,
  `then` at its next start
- `ssh`: `aliases` (`NAME.vmchamp`, `open.NAME.vmchamp`; in another setup
  `NAME.ID.vmchamp`, `open.NAME.ID.vmchamp`), `user`, `port` (the
  forward on 127.0.0.1, if any), `config` (the entry)
- `paths`: where its files are on the host, there or not yet: `settings`, `home`,
  `rules`, `bridge_log`, `build_log`, `cache`, `machine`, `runtime`
- `disk` (only with a machine): `used_bytes` (a vm its own layer on the
  base disk, a container its writable layer), `size_bytes` (a vm disk's
  size), `home_bytes` (the home on the host); a part that could not be
  measured in time is left out
- `made_by_newer`: only for a machine made by a newer vmchamp: `by`, `kind`
  (`machine` or `container`), `rev`, `this_rev`, `fix`. This vmchamp neither
  starts nor replaces it: run `vmchamp self upgrade` first.
- `git_risky`: the entries in the `.git` of the project that make git on the host
  run a program, names only: `FILE KEY` for a config key (`.git/config
  core.pager`), `FILE` for a hook or `info/attributes`. Without
  [clone](setup.md#clone) the machine can write them; start, stop and a
  desktop notice while it runs warn when they are new or changed.
- `asks_open`: how many asks for network rules from the machine wait for
  the user (`vmchamp-info filter ask`, up to 10); the user decides them
  in `vmchamp filter`.

Exit status: 0 if it could look at the machine. 1 if the engine does not
answer (after the JSON with `error`). Any other error: 1, a message on stderr,
no JSON.

## vmchamp unattended ls

```text
Usage: vmchamp unattended ls [--scratch]

Print all machines as JSON, as vmchamp ls lists them. Read-only.

Options:
  --scratch   list only the scratch machines
  -h, --help  show this help

Examples:
  vmchamp unattended ls
```

`machines`, sorted by name, each with:

- `name`: the project name; its ssh host is `NAME.vmchamp` (in another
  setup `NAME.ID.vmchamp`)
- `machine`: `vmchamp-NAME` (in another setup `vmchamp-ID-NAME`)
- `scratch`: true for a scratch machine
- `dir`: the project directory (none for scratch machines)
- `state`: `running` or `stopped`, or what halts it (`paused`, `io-error`, …)
- `backend`: `vm` or `container`
- `other_user`: true for a project you cannot read
- `disk_bytes`: what its own disk takes on the host (as `disk` in ls);
  missing if the engine did not say in time

Exit status: 0 if every machine was listed. If an engine does not answer, its
containers are missing, `error` names `engine`, `message` and `hint`, and it
exits 1 after the JSON (not for the default engine while no project uses
containers). Other errors: 1, stderr, no JSON.

## vmchamp unattended blocked

```text
Usage: vmchamp unattended blocked [options]

Print what mode filtered refused as JSON, with the rule that would
allow each target. Read-only.

Options:
  --events                also list single refusals (the last 10000)
  --kind KIND             show only refusals of KIND: dns, tcp, udp or icmp
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --recent                sort by last seen, not by count
  --since DURATION        show only targets seen in the last DURATION
  -h, --help              show this help

Examples:
  vmchamp unattended blocked
  vmchamp unattended blocked --recent --since 1h
```

What network mode filtered refused, as the blocked pane of `vmchamp filter`
shows it.

- `name`, `network`
- `targets`: `target`, `kinds`, `count`, `first`, `last`; `suggest` (the
  rule line that would allow it); `rule` and `rule_text` if a deny rule refused
  it; `allowed_by` and `allowed_text` if a rule allows it by now; `group` and `group_suggest` for a name in a group; `hidden`
- `offers`: `allow *.domain` for `names` of one domain
- `live`: true from the running machine, else from the record on the host
- `file`
- `events`: `[]`, with `--events` the last single refusals (10000 while the
  machine runs, else 2000): `time`, `kind`, `name`, `addr`, `port`, `carries`,
  `rule`, `rule_text`

Suggest a rule to the person; `vmchamp filter add` is theirs to run.

## vmchamp unattended groups

```text
Usage: vmchamp unattended groups [-m NAME|DIR] [@GROUP ...]

Print the groups the project rules can use as JSON, or only @GROUP.
A name group given as @GROUP also lists its DNS addresses. Read-only.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp unattended groups
  vmchamp unattended groups @debian @github
```

The groups the project rules may use: `name`, `rules_file`, `global_file`,
`groups`. Each group has:

- `name`, `kind` (`addresses`, `names`, `ports`), `dynamic` (`@lan`, `@host`)
- `source`: `global`, `feature` (with `feature`) or `vmchamp`
- `vmchamps`, `origin`, `description`, `include`, `exclude`, `holds`
- `broken`: why it cannot be used
- `hidden` and `hidden_by`: a vmchamp group hidden by one of the user's;
  `hides`: the warning on the user's group
- `used_by` (rules with `num` and `text`), `used_by_projects`

With `@GROUP` arguments only those groups. A name group then has `live`:
`running`, `error`, `hold_for_seconds`, `names` (with `name`, `entry`, `more` and
`addresses`, each with `address`, `answered` and `open_until`) and `not_asked`.

## vmchamp unattended filter

```text
Usage: vmchamp unattended filter [-m NAME|DIR]

Print the project network rules as JSON: rules, comments, errors
and warnings. Read-only.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp unattended filter
```

The project network rules, as `vmchamp filter` shows them.

- `name`, `network`, `file`
- `rules`: `num`, `line`, `text`, `words`, `comment`, `broken`
- `groups_used`
- `errors`: `file`, `line`, `error`; `goes_by` (what the netd of the machine uses
  meanwhile) and `last_good`
- `warnings`: rules that never match, broken groups, outside resolvers,
  duplicate entries, hidden groups
- `shared_hosts`: `rule`, `text`, `line`, `hosts` (`host`, `entry`, `opens`)

Rule numbers change when a rule above is removed: read them right before
`vmchamp filter rm N`, or remove by the rule's text.

## vmchamp unattended self status

```text
Usage: vmchamp unattended self status

Print vmchamp self status as JSON, every check included. Read-only.

Options:
  -h, --help  show this help

Examples:
  vmchamp unattended self status
```

`vmchamp self status` as JSON, with every item, also the fine ones.

- `errors`, `warnings`: counts
- `sections`: `title` and `items`, each with `status` (`info`, `ok`, `warning`,
  `error`), `label`, `detail`, `hint`, `brief`

Exit status: 1 if any item is an error, else 0.

## vmchamp unattended desktop

```text
Usage: vmchamp unattended desktop [options]

Start the desktop of the running machine, forward it to a VNC socket on
the host until killed, and print it as one JSON line. Opens no viewer.

Options:
  --stop                  stop the machine desktop
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp unattended desktop
  vmchamp unattended desktop --stop
```

Starts the desktop in the running machine (it must have the feature
`desktop`: `vmchamp features add desktop`, then `vmchamp start -d`), forwards
it to a new VNC socket on the host and prints one JSON line once the forward
is up. It then holds the forward until it gets SIGTERM or SIGINT, and removes
the socket. It never opens a viewer and never asks. The desktop keeps running
in the machine after it ends; `--stop` stops it. A machine with the feature
`desktop-gpu` is refused: only `vmchamp start -d --desktop` shows its screen.

- `machine`: the machine name
- `running`: the desktop runs (false after `--stop`)
- `socket`: the VNC socket on the host (0600, in a 0700 dir), while the
  command runs: `vncviewer SOCKET` opens it
- `display`: the X display in the machine: programs started there with
  `DISPLAY=:20` show up on the desktop

```json
{"machine":"app","running":true,"socket":"/run/user/1000/vmchamp/desktop/app-4242.sock","display":":20"}
```

Errors (no machine running, no feature `desktop`) go to stderr; exit status 1.
