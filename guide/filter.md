# vmchamp filter

Control what a machine in network mode `filtered` may reach.

**The easiest way is the filter view:** run `vmchamp filter` in a terminal.
It shows the rules and what was blocked; add, edit, delete and reorder
rules with a key, and allow a blocked target in one step. It shows the
network mode at the top; the rules apply only in `filtered` (change the mode
with `vmchamp setup network=filtered`). The commands below do the same from
scripts.

![The filter view](https://raw.githubusercontent.com/wubbl0rz/assets/master/vmchamp/filter-tui.png)

## Usage

```text
Usage: vmchamp filter [--verbose] [-m NAME|DIR]
       vmchamp filter COMMAND [options] ...

Open the filter view: the rules of mode filtered and what they
blocked. Without a terminal, print the rules.

Commands:
  add      add a rule
  rm       remove a rule
  blocked  show what the rules refused
  test     show which rule decides a connection
  groups   list the groups rules can use

Options:
  --verbose               list rules with each shared host, also in a terminal
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter add allow name/https github.com:@https
```

### How it works

A helper on the host (netd) lets through only what the project's rules allow.
Nothing in the machine is set up, no proxy: apt, pip, npm, git, docker and curl
work as usual. The rules count only in mode `filtered`; see
[network](network.md).

### Allow something

1. See what was refused: `vmchamp filter blocked`. Each target comes with the
   rule that would allow it.
2. Add that rule: `vmchamp filter add allow name/https pypi.org:@https`.
3. Check a target without running anything: `vmchamp filter test https://pypi.org/simple`.

A running machine applies every change at once, for new connections.
In a terminal, `vmchamp filter` opens the filter view; its keys show at the
bottom, `@` switches between the rules and the groups. Changes there apply
only when you save (`Ctrl+S`).

### Asks from the machine

An agent in the machine can ask you for a rule instead of telling you
what to type:

```text
vmchamp-info filter ask "allow name/https @pypi:@https" --why "pip install -r requirements.txt" --wait
```

No notice is sent for an ask (for now): the agent tells you in its reply
to open `vmchamp filter`, and `vmchamp status` and `vmchamp ls` show the
open ask. Decide
in the filter view: the ask is on top of what was blocked, marked
`asked`, and the line below the boxes shows the agent's reason, marked
as the agent's words (vmchamp does not check them). Enter offers:

- **allow until the machine stops**: the rule goes in with the note
  `asked by app · until stop`; `vmchamp stop` (or the machine stopping
  by itself) takes it out again.
- **allow always**: the rule stays, noted `asked by app`.
- **deny**: no rule; the machine cannot ask for it again for an hour.

`d` on the ask denies at once. As every change in the view, the answer
counts once you save (`Ctrl+S`); quit without saving and the ask stays
open. The agent's `--wait` returns as soon as you saved.

The machine is not trusted, so an ask is limited: only narrow rules
(names, `*.name` and groups of names, as `vmchamp-info filter test`
suggests them). `*`, networks, addresses and groups such as `@internet`,
`@lan`, `@host`, `@private` or `@metadata` are refused in the machine
without asking you. One ask is open at a time; the agent's reason is cut
to 200 characters, without control or invisible characters. An ask only
asks: nothing in the machine adds a rule. Asks go over the same channel as
`vmchamp-info filter`; nothing new is opened for them, and outside mode
`filtered` they are refused.

### Rule syntax

One rule per line, outbound only. The first matching rule decides; nothing
matched is denied. `#` starts a comment.

```
allow|deny ip/tcp|ip/udp|ip/icmp TARGET:PORTS    by address
allow|deny name/https|name/http  NAME:PORTS      by name
```

```
allow name/https github.com:@https
allow name/http @distro:@http
allow name/https *.example.com:@https
allow ip/tcp github.com:@ssh          # git over ssh
deny ip/tcp @lan:@allports
allow ip/tcp @internet:@allports
allow ip/tcp @host:5432               # the host's localhost
```

Quote a rule with `*` on the command line: `'*.example.com:@https'`.

#### Targets of `ip/`

- a network with prefix: `8.8.8.8/32`, `10.1.0.0/16`, `0.0.0.0/0`
- an address group: `@internet`, `@private`, `@lan` (the host's networks),
  `@host` (the host's localhost, at the machine's host alias)
- a name: the addresses the machine's DNS handed out for it. A CDN address
  serves many names.

`@internet` is every address except private, loopback, link-local, CGNAT,
multicast and reserved ones. A LAN in public address space is inside it: put
`deny ip/tcp @lan:@allports` above an allow of `@internet`. The host's own
addresses are always refused; reach the host only through `@host`.

#### Targets of `name/`

`name/https` checks the TLS server name, `name/http` the HTTP Host of each
request. The target is a name, `*.name` (subdomains at any depth, not the name
itself), `*` (any name) or a name group such as `@debian`. An allow takes only
connections to addresses the DNS handed out for a name of the same rule.

#### Ports

Ports are required, except for `ip/icmp`: `22`, `8000-8100`, or a port group:
`@https`, `@http`, `@web`, `@ssh`, `@dns`, `@allports`.

### DNS and leaks

- The machine's DNS answers only names that an allow rule mentions. Other names
  do not exist (NXDOMAIN). Answers are IPv4 only; machines have no IPv6.
- An address handed out for a name stays open for it 15 minutes after the last
  answer. Open connections stay.
- `allow name/https *:@https` is HTTPS to any name, so data can still leave.
  Keep names narrow to limit that.
- A wildcard lets the machine send data to that domain's name servers through
  lookups (at most 40 a second).
- HTTP/3 (udp 443) is blocked unless an `ip/udp` rule allows it.
- Rules that reach other DNS servers bypass the rules; `vmchamp filter` warns.
- Some hosts serve anyone's files (github.com, s3, cdn.jsdelivr.net, ...).
  `vmchamp filter` names the rules that open them; `--verbose` lists each host.

### Files and errors

The rules live on the host in `~/.config/vmchamp/projects/`, beside the
project's settings, where no machine writes. A rules file reached through a
symlink into the project or its home is refused. A new rules file starts with
suggestions, commented out: the Linux's mirrors and the features' hosts.

If a rules, groups or feature file has an error, the machine keeps the last
version without errors. Without one since the machine started, everything is
denied. A broken group opens nothing in an allow and takes everything on its
ports in a deny. `vmchamp filter`, `filter test` and `status` name the errors.

## vmchamp filter add

```text
Usage: vmchamp filter add [options] RULE

Add a network rule, last by default. To pick from what was
blocked: vmchamp filter.

RULE:
  allow|deny ip/tcp|ip/udp|ip/icmp NET|@GROUP|NAME:PORTS
  allow|deny name/https|name/http NAME|*.NAME|*|@GROUP:PORTS

Options:
  --top                   insert as the first rule
  --at N                  insert as rule N
  --note TEXT             add TEXT as a comment
  --verbose               list the shared hosts the rule opens
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter add allow name/https registry.npmjs.org:@https
  vmchamp filter add --note "build box" allow ip/tcp 1.2.3.4/32:22
```

Add a rule last, first with `--top`, or as rule N with `--at N` (counted from
1). `--note TEXT` writes `# TEXT` after it. A `#` in the rule itself is
refused, as are rules that do not parse or exist already. It warns if the rule
never matches (move it up with `--top` or `--at`), if it makes a rule below
never match, and which shared hosts it opens. Comments and other lines stay.

It needs a rule: to pick one from what was blocked, open the filter view with
`vmchamp filter`.

## vmchamp filter rm

```text
Usage: vmchamp filter rm [-m NAME|DIR] N | RULE

Remove rule N or every rule with the text RULE.
Without an argument, in a terminal, pick one in the filter view.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter rm 2
  vmchamp filter rm allow name/https github.com:@https
```

Remove rule N as `vmchamp filter` numbers it, or every rule with the given
text. Numbers shift when a rule above goes, so
scripts read them from `vmchamp unattended filter` first, or remove by text.
Without an argument, in a terminal, it opens the filter view on the rules.

## vmchamp filter blocked

```text
Usage: vmchamp filter blocked [options] [TEXT]

Show what the rules refused, with the rule that would allow it.
TEXT shows only the targets that contain it.

Options:
  --recent                sort by last seen, not by count
  --since DURATION        show only targets seen in the last DURATION
  --kind KIND             show only refusals of KIND: dns, tcp, udp or icmp
  --follow                show new blocks as they happen
  --clear                 empty the record
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter blocked
  vmchamp filter blocked --recent --since 1h
  vmchamp filter blocked --kind dns pypi
```

List what the rules refused, by target (name, `name:port` or
`address:port`): how often, when last, as what (`dns`, `tcp`, `udp`, `icmp`)
and the rule that would allow it. For names of one domain it also offers
`*.domain`; a name in a group shows the group (column `group`, the names of one
group together) and only the group's rule (`--json` has both; to allow
just the name, write its rule: `allow name/https NAME:@https`). Targets already allowed come last, marked
with the rule that allows them. In the filter view, Enter on a name in a group
asks whether to allow the group or only that name.

- Sorted by count; `--recent` by last seen. `--since 1h` and `--kind dns`
  narrow it; a TEXT matches targets with its letters in order.
- `--follow` shows new blocks until Ctrl+C. `--clear` empties the record
  at once (it is only a record).
- The record keeps the last 10000 blocks, on the host only, and goes with
  `vmchamp rm`. Refusals also go to `vmchamp logs --bridge`.

## vmchamp filter test

```text
Usage: vmchamp filter test [--udp] [-m NAME|DIR] TARGET

Show which rule decides a connection to TARGET: a URL, NAME:PORT or
ADDRESS:PORT. Exit 0 if allowed, 1 if denied, 2 on errors.

Options:
  --udp                   test a udp connection, not tcp
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter test https://pypi.org/simple
  vmchamp filter test github.com:22
  vmchamp filter test --udp 8.8.8.8:53
```

Show which rule decides a connection, and why: the rule, the group entry that
matched, the excludes that skipped a rule above. If nothing allows it, the rule
that would.

| TARGET | tested as |
|---|---|
| `https://pypi.org/simple` | tcp 443 with TLS server name pypi.org; `http://` is the Host on 80 |
| `NAME:PORT` | 443 TLS, 80 HTTP, other ports without a name; each answer where they differ |
| `NAME` | 443, TLS |
| `ADDRESS:PORT` | by address |
| `host:PORT` | the host (`@host`) |

`--udp` tests udp. No machine needs to run. For a file with errors it answers
for the file as it is and says what the machine uses meanwhile. Exit status: 0
allowed (any answer), 1 denied, 2 target, project or rules unreadable.

## vmchamp filter groups

```text
Usage: vmchamp filter groups
       vmchamp filter groups show [--verbose] [-m NAME|DIR] @GROUP

List the groups network rules can use, shared by all projects.
In a terminal, open the filter view to add or edit your own.

Commands:
  show  show one group: entries, content, users

Options:
  -h, --help  show this help

Examples:
  vmchamp filter groups
  vmchamp filter groups show @debian
```

vmchamp ships groups for package mirrors (`@debian`, `@ubuntu`, `@fedora`,
`@alma`, `@arch`, `@cachyos`, and `@distro` for the machine's own Linux),
registries (`@docker-hub`, `@ghcr`, `@quay`, `@gcr`, `@mcr`), forges and
package sites (`@github`, `@gitlab`, `@codeberg`, `@pypi`, `@npm`, `@nodejs`,
`@go`, `@crates`, `@rustup`, `@rubygems`, `@maven`, `@gradle`). Features add
their own. List them with `vmchamp filter groups`; show one, e.g. a Linux's
mirror hosts, with `vmchamp filter groups show @debian`.

Allow packages with the mirror group of the machine's Linux:

```
allow name/http @distro:@http
allow name/https @distro:@https
```

A repository you add yourself keeps its own hosts: allow them too.

Write your own groups in `~/.config/vmchamp/groups`, or in the
`vmchamp filter groups` view. They are global, for all projects:

```
group @office
  include 10.10.0.0/16
  exclude 10.10.5.0/24
```

- Includes come first, then excludes. A blank line ends a group.
- A group holds addresses, names or ports, never other groups. Its kind is that
  of its first entry. A group allows nothing by itself; a rule does.
- A group of yours named like a shipped or feature group hides it (a warning).
  Shipped and feature groups are read-only: make your own, e.g. `@debian-extra`.
- A rules file holds rules only; a group block there is an error.

In a terminal, the groups view lists every group with its origin (global,
feature, vmchamp), and edits your global ones; changes apply when you save, to
running machines at once. Otherwise it lists each group's kind, origin and
content.

In the filter view of a project (`@` from the rules), `a` on a group allows it
in this project's rules: a name group as `allow name/https @GROUP:@https`, an
address group as `allow ip/tcp @GROUP:@allports` (narrow it after, if you
want). The rule goes last and the rules show with it chosen; a suggestion of
the template that is still commented out is turned on instead. `n` makes a new
group there. `vmchamp filter groups` (the global groups view) has no rules: `a`
makes a new group.

## vmchamp filter groups show

```text
Usage: vmchamp filter groups show [--verbose] [-m NAME|DIR] @GROUP

Show a group: its entries, content, origin and the rules that use it.
A name group also shows the addresses the machine's DNS gave lately.

Options:
  --verbose               list every network, address and name, with times
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp filter groups show @debian
  vmchamp filter groups show --verbose @private
```

Show a group as written, what it holds, where it comes from and the rules that
use it. `@lan` is shown as it is now, `@host` at the running machine's address.
A name group also shows, from the running machine in mode filtered, the
addresses its DNS gave for the group's names in the last 15 minutes: up to 3
per name and 5 names per `*.name`; `--verbose` shows all, with times.
