---
name: vmchamp-machine
description: Inside a vmchamp machine - you are in a per-project dev VM or container that vmchamp runs (/work is the project). Use this skill for anything about this machine itself - vmchamp-info (what this machine is, its network mode, features, sudo), a blocked or failing download (pip, npm, git, curl, apt, dnf, docker pull; "Could not resolve host", NXDOMAIN, connection refused or timed out) in network mode filtered, which network rules to ask the user for (vmchamp-info filter ask), missing tools or features, no sudo, docker or podman in a container machine, port forwarding to the host (vmchamp-forward), copying to the host's clipboard (vmchamp-copy), telling the user something is done or needs input (vmchamp-notify, agent hooks), opening files in the user's editor (vmchamp-open), showing GUI programs to the user on the machine desktop (vmchamp-desktop, DISPLAY=:20). Says what you can do in the machine and what only the user can do on the host. Not for running the vmchamp command itself - that is the skill vmchamp.
---

# vmchamp: working inside a vmchamp machine

You are in a vmchamp machine: a dev machine of one project, a VM or a
container, run by `vmchamp` on the user's computer (the host). The
project is at `/work`. You cannot run `vmchamp` host commands from here:
when the host must act, tell the user the exact command to run there.

The other skill, `vmchamp`, is for driving the `vmchamp` command (on the
host, or here for the machines of this machine with the feature
vmchamp); this one is about this machine.

## First: vmchamp-info

    vmchamp-info          # as text
    vmchamp-info -v       # with a line on what each item means
    vmchamp-info --json   # for you: parse this

Fields of `--json` worth knowing:

- `network.mode`: `all`, `internet`, `filtered` or `closed` (below);
  `network.summary` says it in words; `network.host_alias`: where the
  host's 127.0.0.1 is reachable (mode all; filtered with a rule for @host).
- `filter` (mode filtered): the network rules as the host has them
  (`rules`: `num`, `text`, `words`; `groups`; `warnings`), `blocked`:
  what was refused lately with the rule to ask for (`ask`);
  `filter_error`: why they are missing (not connected to the host).
- `sudo`: whether you (the machine user) have sudo (no password).
- `features`: features installed; `features_available`: those the user
  could add on the host (`vmchamp features add NAME`).
- `mounts`, `persistence`: which dirs live on the host (`/work`, the
  home, and the extra dirs the user mounted: under `/vmchamp/host`, at
  their host path). Everything else on the machine disk is lost when
  the machine is replaced (new features, a new Linux, ...). An extra
  dir with `read_only` (text: "read-only") is the host's, live: read
  it, but every write fails (EROFS), also as root, and that is on
  purpose; do not try to remount it or work around it. Need another
  host dir, or to write in one? Ask the user (`vmchamp mounts add DIR`
  on the host).
- `kind` (`vm` or `container`), `engine` (a container's: `docker` or
  `podman`), `distro`, `resources`, `helpers`; `nested` and `kvm` (VMs
  in here), `userns` (a container's: new user namespaces allowed).

## Helpers

- `vmchamp-open [path]`: opens path (default `.`) in an editor on the
  host. `vmchamp-code` (VS Code, else VSCodium), `vmchamp-zed`,
  `vmchamp-cursor`, `vmchamp-jetbrains` pick that editor.
- `... | vmchamp-copy`: puts stdin (UTF-8 text, at most 1 MiB) into the
  host's clipboard, without the line ends at its end. Needs a desktop
  session on the host; the user sees a notification each time and may
  have turned it off (setting clipboard: `vmchamp setup clipboard=quiet`
  or `no` on the host). Invisible format characters
  (bidi controls, zero-width spaces) are refused; 3 copies at once,
  then one every 5 s.
- `vmchamp-notify [--title LABEL] [--popup] TEXT`: shows TEXT as a notice to the
  user: on the host's desktop, or in the user's terminal. Plain text,
  at most 200 characters; the title is always `vmchamp · NAME (machine)`, LABEL
  after it. 5 at once, then one every 5 s; more are dropped. Always
  exits 0 once handed over (safe in hooks), 1 only for a usage error;
  `--test` prints the way it went and exits 1 if it reached nobody.
  `--popup` (experimental) shows it in a vmchamp window with
  an OK button on the host's X display (on a Mac a dialog), else as a
  notice; use it only
  when the user asks for it.
  `-` as the only word reads the text from stdin (first 4 KiB, what
  comes in 5 s, lines joined; empty: no notice, exit 0), e.g.
  `make 2>&1 | tail -1 | vmchamp-notify -`. The user may have turned notices off
  (setting notify: `vmchamp setup notify=no` on the host). For agent
  hooks, e.g. Claude Code in `~/.claude/settings.json`:

      {"hooks": {
        "Notification": [{"hooks": [{"type": "command", "command": "vmchamp-notify --title claude 'needs input'"}]}],
        "Stop": [{"hooks": [{"type": "command", "command": "vmchamp-notify --title claude done"}]}]}}

  Codex (`~/.codex/config.toml`) adds a JSON argument; leave it out:
  `notify = ["sh", "-c", "vmchamp-notify --title codex 'turn done'", "sh"]`.
  Prefer this to an agent's own terminal notices: a tmux or herdr on
  the host swallows those.
- ssh keys: `vmchamp-info` (and `ssh-add -l`) name the keys the user
  gave this machine from the host (`vmchamp auth ssh add`), in an ssh
  session; git signing and ssh to e.g. GitHub use them, nothing can read
  them. A key that asks first makes `git commit`, `git push` or `ssh`
  wait up to 2 minutes while the host shows the user two code words; the
  user types `vmchamp-confirm WORD-WORD` in the machine (also after the
  waiting command ended: it then answers "run the command again", and
  the next run within 2 minutes needs no question). Never run
  `vmchamp-confirm` yourself or guess words: tell the user it waits.
  "agent refused operation": denied, or no answer in time. No keys, or
  another one needed: only the user adds them on the host.
- `vmchamp-forward [hostport:]port...`: makes port of the machine
  reachable on the host at the URL it prints,
  `http://NAME.localhost:hostport` (NAME: that of this machine; tell the
  user that URL, not `localhost:hostport`: a host name of its own
  keeps the host's localhost cookies away from the page). Default host
  port: the same; docker's -p order: `vmchamp-forward 5000:8080` is
  machine 8080 at host 5000. The server must listen on 127.0.0.1 or
  0.0.0.0 in the machine (not only ::1), and should accept any Host
  header (dev servers that check it: allow `.localhost`). Host ports
  1024 or above, not those reserved for the host's services (databases
  such as 5432, 3306, 6379, Docker 2375, Ollama 11434, debuggers such
  as 9229, ...: `vmchamp-forward --help` lists them; take another host
  port, `15432:5432`); all or none: if one fails, none is forwarded.
  Forwards last until the machine stops.
  - `vmchamp-forward` lists the forwards, `vmchamp-forward --list` as
    `hostport:port` lines (for scripts).
  - `vmchamp-forward --stop hostport...` ends them.

All helpers need the host to run the machine with `vmchamp start`; they
work in every network mode, also closed.

### The desktop (feature desktop)

With the feature desktop (`vmchamp-info` lists it under `features`)
the machine has a desktop the user can look at: IceWM and an xterm in
/work on X display `:20` (Xvnc; in a vm on a Mac with Debian or Ubuntu,
Xorg on the machine's own screen), run as your user.

- `vmchamp-desktop start|stop|status` starts it (nothing if it runs),
  stops it with every program on it, or says whether it runs (exit 3
  if not). It runs until stopped or the machine stops.
- GUI programs you start with `DISPLAY=:20` show up on it
  (`vmchamp-desktop start; DISPLAY=:20 firefox &`): a browser for a web
  app, a GUI test, a window the user should check.
- The user sees it on the host with `vmchamp start --desktop` (or
  `vmchamp start -d --desktop` for the window only). Tell them so, e.g.
  `vmchamp-notify 'on the desktop now: vmchamp start -d --desktop'`.
- Without the feature there is no `vmchamp-desktop`: ask the user to
  run `vmchamp features add desktop` on the host (the next start
  replaces the machine). Not on AlmaLinux 10.
- It listens only on a Unix socket, never on TCP; do not start a VNC
  server or X server of your own on a TCP port.

### The GPU desktop (feature desktop-gpu)

With the feature desktop-gpu (a CachyOS vm with the host's GPU, setting
`gpu`) the machine has KDE Plasma (Wayland) on its own GPU screen, run
as your user.

- `vmchamp-plasma start|stop|status` starts it (nothing if it runs),
  stops it with every program on it, or says whether it runs (exit 3
  if not).
- Wayland programs started with `WAYLAND_DISPLAY` set to KWin's socket
  (`wayland-N` in `$XDG_RUNTIME_DIR`) show up on it.
- The user sees it on the host with `vmchamp start --desktop`.
- A machine has this or the feature desktop, never both: here there is
  no `vmchamp-desktop` and no `DISPLAY=:20`.

## Network modes

| mode | reaches |
|---|---|
| `all` | internet, LAN, the host's 127.0.0.1 at `network.host_alias` |
| `internet` | the internet only; not the LAN, not the host |
| `filtered` | only what the project network rules allow |
| `closed` | nothing: no network card, no DNS |

No mode has IPv6. The mode is the user's choice
(`vmchamp setup network=MODE` on the host). Do not ask to change it just to get your task done; ask
for a rule (filtered) or tell the user what is missing.

The user may open the network until the machine stops (`vmchamp setup
network=internet-until-stop` on the host; you cannot): then
`network.until_stop` is true, `network.then` says the mode of the next
start, and the prompt shows `(internet until stop)`. It goes back at
the next stop; do not rely on it.

### When something is blocked

Do NOT try to get around it: no other DNS resolvers, no raw IP
addresses, no proxies, mirrors or tunnels, no downloading through
another allowed host. That is circumventing the user's decision. Stop
and report instead.

In `filtered`, a denied name does not exist: "Could not resolve host",
"Name or service not known", "Temporary failure in name resolution",
NXDOMAIN. A denied address times out or is refused. The DNS answers
only names the rules allow, with IPv4 addresses only.

First look, in the machine (read only: nothing in here changes the
rules):

    vmchamp-info filter                        # the rules in words, their groups, errors
    vmchamp-info filter test https://pypi.org  # which rule decides, and the rule to ask for
    vmchamp-info filter blocked                # what netd refused lately, with the rule for each

`filter test` takes a URL, a name, `name:port`, `address:port` or
`host:port` (`--udp` for udp); it exits 0 if allowed, 1 if denied, 2 if
it cannot tell (not connected to the host: the user runs `vmchamp start`; or
it depends on the address the name resolves to, and it says so). When denied
it says `ask for: <rule>` and, if the name is in a group, the group's
rule. With `-v`, `filter test` and `filter blocked` also print each rule
as the host command, alone on its line, to hand the user to paste (it
names this machine, so it works in any folder on the host):
`vmchamp filter add -m myapp "allow name/https @pypi:@https"`.

Then ask the user for exactly that rule (or the group), from here:

    vmchamp-info filter ask "allow name/https @pypi:@https" --why "pip install -r requirements.txt" --wait

Need several rules (say crates, PyPI and Docker Hub)? Find them all
first, then ask for each without `--wait` (one rule per ask, up to 10
open at once), tell the user once, and then run each ask again with
`--wait`: the user decides them together and saves once, so after the
first wait the others return at once.

    vmchamp-info filter ask "allow name/https @pypi:@https" --why "pip install -r requirements.txt"
    vmchamp-info filter ask "allow name/https crates.io:@https" --why "cargo build"
    vmchamp-info filter ask "allow name/https @pypi:@https" --why "pip install -r requirements.txt" --wait
    vmchamp-info filter ask "allow name/https crates.io:@https" --why "cargo build" --wait

No notice goes to the user: tell them yourself, in your reply (before
you wait), "please open `vmchamp filter` on the host and allow or deny
RULE" (all the rules, in one message). They decide there (the asks are
on top, each with your why marked as yours): allow until the machine
stops, allow always, or deny. `--wait [10m]` waits for the answer: exit
0 allowed (go on, the rule applies at once), 1 denied or refused, 3 no
answer yet (the ask stays open; `vmchamp-info filter ask --status`
shows it later, `--json` for both). Rules:

- Only narrow rules: `allow name/https` or `allow name/http` to names,
  `*.name` and name groups, on one port (`@https`, `@http` or one
  number). `*`, `ip/` rules, port ranges, `@allports`, networks,
  addresses, groups such as `@internet`, `@lan`, `@host`, `@private`,
  `*.` a public suffix (`*.github.io`) and wildcard-DNS services
  (`nip.io`, `sslip.io`) are refused without asking: never try. For
  such a rule hand the user the host command (`-v`) instead.
- Up to 10 asks open at once; ask only for what the task needs. A
  denied rule is not asked again for 5 minutes. Do not ask again in other
  words: a denial is the user's answer. Stop and report what you could
  not do.
- `--why` is one honest sentence: what you run and why it needs the
  name. The user sees it marked as yours.
- Without an answer (exit 3), say again in your reply that the ask
  waits in `vmchamp filter` and do other work; do not loop on asks.

Without the bridge (exit 2: not connected to the host) or when the ask
is refused as too wide, tell the user instead, the easy way first: on
the host, `vmchamp filter` opens the filter view, which lists what was
blocked; there they select the entry and press Enter to allow it. Give
exactly that rule (or the group), never "internet" or a wider mode, as
commands for the host:

    vmchamp filter add allow name/https pypi.org:@https
    vmchamp filter add allow name/https files.pythonhosted.org:@https

or, for both at once, the group: `vmchamp filter add allow name/https @pypi:@https`.

Rule format: `allow|deny <kind>/<proto> <target>:<ports>`

- `name/https`, `name/http`: by the name the connection carries (TLS
  server name, HTTP Host). Target: a name (`pypi.org`), its subdomains
  (`*.github.com`, not github.com itself), any name (`*`) or a name
  group (`@debian`).
- `ip/tcp`, `ip/udp`, `ip/icmp`: by the destination address. Target: a
  network with its prefix (`10.1.0.0/16`, `1.2.3.4/32`), an address
  group (`@internet`, `@lan`: the host's networks, `@host`: the host's
  127.0.0.1, at `network.host_alias`), or a name: the addresses the DNS
  handed out for it.
- ports, mandatory (not for `ip/icmp`): `22`, `8000-8100` or a port group
  (`@https`, `@http`, `@ssh`, `@web`, `@dns`, `@allports`).
- Groups (`@name`) are named sets of names, addresses or ports; the
  user lists them with `vmchamp filter groups`. vmchamp ships name
  groups for common services: `@github` `@gitlab` `@codeberg` (git
  hosting), `@pypi` `@npm` `@nodejs` `@go` `@crates` `@rustup`
  `@rubygems` `@maven` `@gradle` (package registries and toolchains),
  `@docker-hub` `@ghcr` `@quay` `@gcr` `@mcr` (container registries),
  `@claude-code` `@codex` `@antigravity` (coding agents' sign-in and
  model), one per distro family (`@debian`, ...) and `@distro`
  (that of this machine). Prefer the group when a tool needs several of its
  names. `@codex-run` is for a Codex that got its login from the host
  (`auth = codex`): the model only, no sign-in.
- The first rule that matches decides; nothing matched is denied.
  `vmchamp filter add --top <rule>` (or `--at N`) puts a rule first, e.g.
  a deny above a broader allow. A reason goes in `--note "why"` (it
  becomes the rule's comment on the host), never as a `#` in the rule.
- `vmchamp filter` lists them (numbered), `vmchamp filter rm <N|rule>`
  removes one; in a terminal `vmchamp filter` opens the filter view,
  where the rules and the groups (`@`) are changed.
- Changes apply at once, to new connections: no restart.

Common needs (suggest only what the task needs, the narrowest rule):

- pip: `allow name/https @pypi:@https` (pypi.org and
  files.pythonhosted.org)
- npm: `allow name/https @npm:@https`
- git over https: `allow name/https @github:@https` (or only
  `github.com`, if that is all the task needs)
- git over ssh: `allow ip/tcp github.com:@ssh` (ssh carries no name to
  check, so this goes by the name's addresses: suggest it only for hosts
  whose addresses are their own)
- Go modules: `allow name/https @go:@https`; Rust: `@crates`, `@rustup`
- mise (feature mise): `allow name/https @mise:@https` (mise itself; the
  tools it installs come from their own hosts, often `@github`)
- Nix and devbox (feature nix): `allow name/https @nix:@https` (flake
  inputs from GitHub: `@github`)
- docker/podman pulls from Docker Hub: `allow name/https @docker-hub:@https`
  (the features docker and podman suggest it; Docker's own package
  updates: `@docker-ce`)
- distro packages (apt, dnf, pacman): the distro's group, as
  `allow name/http @debian:@http` and `allow name/https @debian:@https`
  (or `@distro`, the Linux of this machine)
- a service on the host's localhost: `allow ip/tcp @host:5432`

Name the host the error shows; do not guess wide rules like
`allow name/https *:@https` or `allow ip/tcp @internet:@allports`. You only suggest rules: never add, approve or edit rules
yourself, and never claim a rule was added. The user decides. After the
user says it is done, retry.

In `internet`: the LAN and the host are not reachable, rules do not
apply, and their names do not resolve (NXDOMAIN: `.local`, single
labels, the host's name, any name with only private addresses). In `closed`: nothing is reachable; files come in through `/work`.
In both, tell the user what you need; do not work around it.

## Software

- Features (docker, podman, build, mise, chrome, nix, desktop, desktop-gpu, vmchamp, the user's
  own) are installed only when the machine is made, from the project
  settings. You cannot install a feature in the machine. To get one,
  ask the user to run `vmchamp features add NAME` on the host; the next
  `vmchamp start` replaces the machine (only `/work` and the home
  survive).
  `vmchamp-info --json` lists `features` and `features_available`.
- Machines of your own in this one: the feature vmchamp puts `vmchamp`
  on the PATH. It is vm only and needs the feature docker or podman,
  or nested (the user turns those on: `vmchamp features add docker`,
  `vmchamp setup nested=true`). The first start of an inner
  machine builds a base inside: minutes and GBs of disk. Inner machines
  get no more network than this one, and have no vmchamp-open, copy or
  forward to the host.
- `sudo reboot` in the machine: the host starts it again (it rebuilds
  and replaces nothing); after `sudo poweroff` it stays off until the
  user runs `vmchamp start` on the host.
- A vm runs a new kernel from its updates only after the user's
  `vmchamp stop` and `vmchamp start` on the host, not after a reboot.
- Logs of this machine: `journalctl` (`journalctl -b -p warning`,
  `systemctl --failed`); `vmchamp logs` is the host's.
- Packages: with sudo, the distro's package manager (`sudo apt-get
  install ...`, `sudo dnf install ...`, `sudo pacman -S ...`); without
  network access to its mirrors, ask for a rule (above). Tools for
  your account alone: mise (if the feature is on), with the feature nix
  `devbox global add PKG` (the Nix store is in the home and stays; the
  package is on the PATH in the same shell), pip/npm/cargo in the home or
  the project. Installs outside the home and `/work` are lost when the
  machine is replaced: say so if it matters, or suggest the feature or
  the project custom setup (the user's script, `run_layer` in
  `vmchamp setup`; `vmchamp-info --json`: `custom`, `custom_user`).
- Claude Code's login may come from the host (`vmchamp auth` there):
  vmchamp then keeps `~/.claude/.credentials.json` current. Do not run
  `/login` or `claude auth logout` here, nor edit that file: a login of
  the machine itself makes vmchamp leave it alone. When Claude Code says
  its login expired, ask the user to run `vmchamp auth claude refresh` on
  the host (`vmchamp auth claude login` once the sign-in ended). Only the
  login comes from the host: where `claude` (or `codex`) itself is missing,
  it is installed in here, e.g. `mise use -g claude-code`.
- Codex's login may come from the host too (`vmchamp auth codex` there):
  vmchamp then writes `~/.codex/auth.json` (an access token, no refresh
  token; Codex here cannot renew it, the host does, about once a day). Do
  not run `codex login` or `codex logout` here, nor edit that file: a
  login of the machine itself makes vmchamp leave it alone. When Codex
  says it is not logged in or its token expired, ask the user to run
  `vmchamp auth` on the host (`vmchamp auth codex login` once the login
  ended).

## sudo

`vmchamp-info --json` says `"sudo": true|false`. With false you have
no way to root in the machine: no sudo, no su, no docker group. Only the
user can be root, from the host (`ssh root.NAME.vmchamp`; the exact host is
`ssh` in `vmchamp-info --json`, with "root." before it). Do not try to get
root; install into the home, or ask the user.

## Limits (do not debug these)

- Container machines (`kind` `container`): no Docker daemon can run
  in them; the docker feature is vm only (the host refuses it there). For
  containers in a container machine use the podman feature (rootless;
  run `podman`, there is no `docker` command).
- Container machines with `userns no` in `vmchamp-info`: new user
  namespaces are refused (`unshare -U`, bubblewrap, Flatpak, the
  sandboxes of Chrome and Electron, rootless containers: "Operation not
  permitted"); the features podman and chrome turn them on (`vmchamp features
  add podman` on the host). Kernel keyrings (`keyctl`) are not available in any
  container machine (ENOSYS), nor the kernel crypto socket `AF_ALG`
  (EPERM); /work and the home are nosuid.
- Docker and Podman (features docker, podman) take a /16 of
  10.123.0.0-10.127.255.255 for their networks in the machine, one free
  of the host's networks, chosen at each start (Docker's when the machine
  boots). To pick your own, set bip and default-address-pools in
  `/etc/docker/daemon.json` (Podman: default_subnet_pools in a
  containers.conf) and restart docker; vmchamp leaves it then.
  Where the kernel lacks `xt_addrtype` (AlmaLinux 10 vm) Docker uses its
  nftables firewall backend (`nft list ruleset`, not `iptables -L`).
- Fedora and AlmaLinux: a non-login `bash` gets the prompt and mise
  only if `~/.bashrc` sources `/etc/bashrc`; `bash -l` always does.
- The feature podman does not fit an AlmaLinux 8 container machine (the
  host refuses it).
- The feature podman brings `podman` only, no `docker` command: with
  podman alone, run `podman` (`podman run`, `podman build`, `podman
  compose`), not `docker`. With both features `docker` is Docker's.
  On AlmaLinux 8 the two cannot be on together (EL 8's podman needs runc,
  which Docker's containerd.io refuses).
- No IPv6 in any network mode.
- GUI (X11) programs show on the host only when the user logged in
  with `ssh -X NAME.vmchamp` (untrusted: limited access to the host's display,
  some programs misbehave) or `ssh -Y NAME.vmchamp` (trusted: the machine can
  read the host's keystrokes and screen; only the user chooses it).
  `DISPLAY` is set then (`localhost:10.0` or so); without it there is
  no display: do not try to get one, ask the user.
- The machine cannot reach the ssh port of any vmchamp machine.
