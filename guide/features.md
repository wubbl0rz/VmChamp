# vmchamp features

Install software into machines with features, and write your own.

## Usage

```text
Usage: vmchamp features [--names]
       vmchamp features COMMAND [options] ...

List the features, built-in and yours, those of the project marked.

Commands:
  add     add features to the project
  rm      remove features from the project
  new     make your own feature from a template
  edit    open your feature in the editor
  delete  delete your feature
  test    install it in throwaway layers on each Linux

Options:
  --names     print only the names, one per line
  -h, --help  show this help

Examples:
  vmchamp features add docker
  vmchamp features new mytools
```

### How features work

- The features of a project are a setting: add and remove them with
  `vmchamp features add` and `rm`, or pick them in `vmchamp setup`.
- `start` installs them once per Linux, base and set of features into a cached
  layer. Every project with the same set starts from it. On vm the layer is a
  qcow2 overlay of the base disk; on container it is an image.
- Layers are built on network `internet`, not under the project network mode.
- A changed set of features, or a changed feature file, makes the machine
  outdated: the next start replaces it. Changes to comments or layout do not.
- A feature must not write into `/home` or `/root`: the home in a machine is the
  host's. A service that does not start is only a warning.
- Some features fit only a vm, only a container or some Linuxes, or need other
  features. setup shows them dimmed with the reason. It never turns on what they
  need for you.

### Your own features

Your features are files in `~/.config/vmchamp/features/NAME.toml`. Make one
with `vmchamp features new`, try it with `vmchamp features test`, then add it
to a project with `vmchamp features add`. Built-in feature names are refused. At
most 32 features of 64 KiB each.

### File format

The file is TOML with `#` comments. Put plain keys (`summary`, `services`,
`groups`, `hosts`) before the first table. Write a script as a multi-line
string: between `'''` a backslash stays as it is, between `"""` write `\\`.

#### Linux keys

`packages`, `notHere`, `repos`, `enableRepos`, `sources` and `script` hold one
entry per Linux. The first key that matches the machine counts, most specific
first:

| key | matches |
|---|---|
| `ubuntu-22.04` | ID-VERSION_ID from `/etc/os-release`, e.g. `debian-12` |
| `almalinux-8` | ID and major version |
| `ubuntu` | ID: `debian`, `ubuntu`, `fedora`, `almalinux`, `arch`, `cachyos` |
| `debian` | first ID_LIKE: `debian` for Ubuntu, `rhel` for AlmaLinux, `arch` for CachyOS |
| `default` | any other |

A machine that no key matches fails to install the feature. Give each family
(`debian`, `ubuntu`, `fedora`, `rhel`, `arch`) an entry, or give `default`.
Quote a key with a dot: `"ubuntu-22.04" = [...]`.

#### Top-level keys

| key | type | meaning |
|---|---|---|
| `summary` | string | one line, shown by setup and `vmchamp features` |
| `packages` | Linux → list | packages by the distro's names; an empty list installs nothing but still matches; `@id` is a dnf group on fedora and rhel |
| `notHere` | Linux → string | why it does not install there, e.g. `almalinux-8 = "too old"`; must come before a key that installs there |
| `script` | Linux → string | shell script, run as root with `sh -eu` after the packages; a key without one takes a less specific key's script |
| `hosts` | list | hosts the script downloads from: named in the error when an install fails in network mode filtered; for rules use `filter` |
| `services` | list | systemd services to enable and start |
| `groups` | list | groups the machine user joins; refused with sudo no |
| `repos` | Linux → list of tables | extra package repositories; apt and dnf only, refused on Arch and CachyOS |
| `enableRepos` | Linux → list | the distro's own dnf repos: `epel` installs epel-release, others (`crb`, `powertools`) are enabled |
| `sources` | Linux → list of tables | alternative ways to get the feature |
| `filter` | table | what the feature brings to network mode filtered |
| `requires` | table | where the feature fits and what it needs |

The script gets `VMCHAMP_FEATURE`, `VMCHAMP_USER`, `VMCHAMP_FAMILY` (`debian`,
`ubuntu`, `fedora`, `rhel` or `arch`), `VMCHAMP_PKG` (`apt`, `dnf` or `pacman`),
`VMCHAMP_KIND` (`vm` or `container`), `ID` and `VERSION_ID`.
`HOME` is a temporary directory.

#### `repos`

| key | type | meaning |
|---|---|---|
| `name` | string | short name, for its file |
| `url` | string | https; for dnf it may contain `$releasever` and `$basearch` |
| `suites` | string | apt only; default: the release's codename |
| `components` | string | apt only, e.g. `main` |
| `key` | string | https URL of the signing key, trusted for this repository only |
| `fingerprint` | string | the key's full fingerprint, as `gpg --show-keys` prints it |

#### `sources`

Sources are listed preferred first. At a Linux key they replace `packages`,
`repos` and `enableRepos`.

| key | type | meaning |
|---|---|---|
| `name` | string | where it comes from |
| `probe` | string | https URL: 200 takes this source, 404 tries the next, else error; `$codename`, `$version_id`, `$major`, `$arch` are filled in; only the last source may lack it |
| `packages` | list | its packages |
| `repos` | list of tables | its repositories, as above |
| `enableRepos` | list | the dnf repositories it turns on |

#### `filter`

Not part of the layer: changing it builds nothing.

| key | type | meaning |
|---|---|---|
| `groups` | name → list | name groups (without `@`) the rules of every project may use; the name must be unique |
| `suggest` | list | rules a new rules file suggests, commented out |

#### `requires`

Not part of the layer. setup shows the feature dimmed where it does not fit;
start refuses it there.

| key | type | meaning |
|---|---|---|
| `kind` | list | machine kinds it fits: `vm`, `container` |
| `linux` | list | Linuxes it fits: a family or a setup name, e.g. `alma9` |
| `hint` | string | what to take instead, shown after the reason |
| `features` | list | other features the machine must have |
| `kvm` | bool | needs `/dev/kvm` (a vm with nested) |
| `gpu` | string | needs the setting `gpu=native`; the text is the hint shown after the reason |
| `any` | list of tables | alternatives with `features`, `kvm` or both; one is enough |
| `unfit` | list of tables | machines it does not work on: `kind`, `linux`, `features`, and `why` |
| `userns` | bool | makes user namespaces in a container machine |
| `setuid` | bool | runs setuid helpers in a container machine with sudo no |

### Example

```toml
summary = "httpie and a config file"
hosts = ["example.com"]
services = ["example"]
groups = ["example"]

[packages]
debian = ["httpie"]
fedora = ["httpie"]
rhel = ["httpie"]
arch = ["httpie"]

[notHere]
almalinux-8 = "too old"

[enableRepos]
rhel = ["epel"]

[script]
default = '''
printf '%s\n' "user=$VMCHAMP_USER" > /etc/example.conf
'''

[[repos.debian]]
name = "example"
url = "https://example.com/deb"
components = "main"
key = "https://example.com/gpg-key.pub"
fingerprint = "0123 4567 89AB CDEF 0123 4567 89AB CDEF 0123 4567"

[[sources.ubuntu]]
name = "example.com"
probe = "https://example.com/deb/dists/$codename/Release"
packages = ["httpie"]
[[sources.ubuntu.repos]]
name = "example"
url = "https://example.com/deb"
suites = "stable"
components = "main"
key = "https://example.com/gpg-key.pub"
fingerprint = "0123 4567 89AB CDEF 0123 4567 89AB CDEF 0123 4567"
[[sources.ubuntu]]
name = "the distro's own"
packages = ["httpie"]

[filter]
groups = { example = ["example.com", "*.cdn.example.com"] }
suggest = ["allow name/https @example:@https  # updates"]

[requires]
kind = ["vm", "container"]
features = ["build"]
any = [{ features = ["docker"] }, { kvm = true }]
unfit = [{ kind = ["container"], linux = ["alma8"], why = "too old" }]
hint = "take podman"
```

### Built-in features

- `build`: C/C++ build tools (build-essential, base-devel, …).
- `chrome`: Google Chrome (on Arch Chromium), run as `chromium`. Network mode
  filtered: `@chrome`.
- `mise`: mise, for tools and runtimes (node, python, go, …). Network mode
  filtered: `@mise`, and rules for the hosts the tools come from.
- `desktop`: a desktop to look at, on vm and container: Xvnc (TigerVNC) with
  IceWM, an xterm and the vmchamp wallpaper. `vmchamp start --desktop` opens it
  in a VNC viewer on the host ([start](start.md#the-desktop)). In the machine,
  `vmchamp-desktop start|stop|status` runs it as your user on display `:20`
  (`DISPLAY=:20` puts a program on it); it runs until stopped or the machine
  stops. Xvnc listens only on a Unix socket (0600) in your runtime dir, never on
  TCP, and asks no password: only you reach it, over ssh. Nothing goes into the
  home. On a Mac a Debian or Ubuntu vm has it on its own screen instead
  ([macos](macos.md#the-desktop)). Not on alma10 (no X server, no IceWM), not together with
  `desktop-gpu` (take one: `desktop-gpu` on a GPU machine).
- `docker`: vm only (dockerd needs CAP_SYS_ADMIN). Its networks in the
  machine use the first of `10.123.0.0/16` … `10.127.0.0/16` free of the host's
  networks, chosen when the machine boots and kept while free (Docker restarts
  for a move; networks made before keep their addresses until made again). A
  `bip` and `default-address-pools` of your own in `/etc/docker/daemon.json`
  stay as they are.
- `nix`: Nix and devbox for the machine user, on vm and container.
  Single-user: no root daemon, root never runs Nix. The store lives in the
  machine home (`~/.nix`, mounted on `/nix`), so packages, `nix profile` and
  `devbox global` survive a new machine; `vmchamp rm` deletes it with the home.
  On a Mac it is a disk (vm) or a volume of the engine (container) instead,
  which goes with the home too ([macos](macos.md)).
  Nix is pinned and checked (version and sha256); packages come from
  `cache.nixos.org`, signatures required. devbox is nixpkgs' build (no
  telemetry), of a pinned nixpkgs release (sha256 checked). Pin a version with `devbox global add jq@1.7.1` or `nix profile
  add github:NixOS/nixpkgs/<commit>#jq`. Do not run `nix` with sudo: the
  store belongs to you. In a container machine builds from source run without
  Nix's sandbox (the container cannot make one). Network mode filtered: `@nix`.
- `desktop-gpu`: KDE Plasma (Wayland) on the GPU screen of a vm (setting
  `gpu`), not in a VNC server: `vmchamp start --desktop` shows it. CachyOS
  only, set up as CachyOS's installer sets up its KDE: CachyOS's look and
  settings (`cachyos-kde-settings`, which brings `cachyos-settings`: zram,
  ananicy-cpp), Konsole, Dolphin, Kate and the usual KDE programs, with
  vmchamp's wallpaper as the default (one you pick in Plasma wins). In the
  machine, `vmchamp-plasma start|stop|status|paste` runs it as your user, a
  logind session on seat0 without a display manager (unit
  `vmchamp-plasma@USER`, its log in `$XDG_RUNTIME_DIR/vmchamp-plasma.log`);
  `eglinfo`, `vulkaninfo`, `glmark2` and `vkmark` measure the GPU. The
  screen does not lock by itself and the machine does not sleep. Not
  together with `desktop`.
- `podman`: rootless, on vm and container. Docker API clients find it at
  `$XDG_RUNTIME_DIR/podman/podman.sock`. Not on alma8 in a container machine,
  and not together with docker on alma8.
  Its networks get a pool of the same range, apart from Docker's
  (`/etc/containers/containers.conf.d/60-vmchamp-net.conf`); a
  `default_subnet` of your own wins.
- `vmchamp`: the host's vmchamp, read-only, for machines inside the machine.
  vm only; needs docker, podman or nested. Inner machines have no bridge.

## vmchamp features add

```text
Usage: vmchamp features add [-m NAME|DIR] FEATURE...

Add features to the project. The next start applies them: a new
machine, the files in /work and the home stay.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp features add docker
  vmchamp features add -m myapp podman mise
```

Add features to the project settings, as the setup form would: each must be
a feature there is, and the set must fit the machine (backend, Linux, sudo,
the engine). A feature that does not fit is refused with the reason, and
nothing changes; one the project has already is only said. Add what a feature
needs in the same command: `vmchamp features add vmchamp podman`.

`-m` names another project: a machine name or a directory, as in other
commands.

Nothing changes in a running machine. The next `vmchamp start` says the
machine has updates and asks to rebuild it: `/work` and the home stay, what
was installed by hand and Docker's data go. A new feature's network suggestions
are listed if the project has a rules file already.

## vmchamp features rm

```text
Usage: vmchamp features rm [-m NAME|DIR] FEATURE...

Remove features from the project. The next start applies it: a new
machine, the files in /work and the home stay.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp features rm docker
  vmchamp features rm -m myapp podman mise
```

Remove features from the project settings. A feature another one needs is
refused while that one stays: remove both. One the project does not have is
only said. As add, the next `vmchamp start` applies it in a new machine.

Also removes a feature of yours that is not there any more (deleted since),
which keeps the project from starting.

## vmchamp features new

```text
Usage: vmchamp features new NAME [--from FEATURE]

Make your own feature in ~/.config/vmchamp/features/NAME.toml from
a template and check it. No editor opens: vmchamp features edit NAME.

Options:
  --from FEATURE  start from a copy of FEATURE, not the template
  -h, --help      show this help

Examples:
  vmchamp features new mytools
  vmchamp features new mydocker --from docker
```

Create `~/.config/vmchamp/features/NAME.toml` from a short template and check
it, as `features edit` does when the editor closes. No editor opens, with a
terminal or without: change the file with `vmchamp features edit NAME` or any
editor. The template installs `tree` on every family and has commented-out
lines for a script and services.

`--from FEATURE` starts from a copy of another feature, built-in or yours,
comments and all. FEATURE stays unchanged. A copy of a built-in hides its
network groups (a warning); a copy of your own does not parse until you rename
its groups.

## vmchamp features edit

```text
Usage: vmchamp features edit NAME

Open your feature in $VISUAL or $EDITOR, else vi, and check it
when the editor closes. Built-in features cannot be edited.

Options:
  -h, --help  show this help

Examples:
  vmchamp features edit mytools
```

Open your feature in `$VISUAL` or `$EDITOR`, else vi. Built-in features cannot
be edited: copy one with `features new --from`.

When the editor closes, vmchamp checks the file. Errors: a line that does not
parse, an unknown key, a value not allowed, a network group name used
elsewhere. Warnings: a family without an entry, no summary, nothing to install,
a group that hides a vmchamp group. On an error it offers the editor again.
Projects with a broken feature fail to start until it parses. An emptied
file gets the template of `features new` back: the editor opens again with
it, a comment at the top and a line in the terminal say so, and closing it
without a change saves the template.

A change of meaning makes every machine with the feature outdated. A changed
network group applies to running machines at once; edit names the projects
whose rules use it.

## vmchamp features delete

```text
Usage: vmchamp features delete NAME

Delete your own feature, after asking. Projects that still have it
fail to start until vmchamp features rm takes it out.

Options:
  -y, --yes   do not ask
  -h, --help  show this help

Examples:
  vmchamp features delete mytools
```

Delete your feature after asking. It names the projects and scratch machines
that still have it: they fail to start until `vmchamp features rm` takes it
out. Without a terminal it needs `--yes`. Running
machines lose the feature's network groups at once. A built-in feature cannot
be deleted; `features rm` takes it out of a project.

## vmchamp features test

```text
Usage: vmchamp features test [options] NAME

Install a feature in throwaway layers on each Linux, as a start
would, and show a table of the results.

Options:
  --container    test in containers (default)
  --vm           test in VMs
  --all          test in containers and VMs
  --distro LIST  test on these Linuxes, comma-separated, or all
  -h, --help     show this help

Examples:
  vmchamp features test docker
  vmchamp features test mytools --vm
  vmchamp features test docker --distro debian,alma9
```

Install the feature alone, without what it requires, in throwaway layers on
each Linux, 3 at a time. `--distro` takes names (e.g. `debian,alma9`), a family
or `all`; the default is each family's default Linux. A missing base is built
first and kept.

Each Linux ends as ok, failed (with the last lines of output), or skipped (no
entry for the family, or the feature never fits there). The layers are removed;
each install's output stays in `~/.cache/vmchamp/features-test/NAME`.
