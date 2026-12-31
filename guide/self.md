# vmchamp self

Check, configure, upgrade, repair or remove vmchamp itself on this host.

## Usage

```text
Usage: vmchamp self COMMAND [options]

Manage vmchamp itself on this host. Works outside a project.

Commands:
  status     check the host and list problems with fixes
  upgrade    install the newest signed release
  config     show or change the vmchamp settings
  rebuild    rebuild the base images with fresh packages
  repair     set up the parts of vmchamp again
  uninstall  remove everything vmchamp keeps on this host

Options:
  -h, --help  show this help

Examples:
  vmchamp self status
  vmchamp self upgrade
  vmchamp self config user=champ
```

`vmchamp self` works outside a project and takes no `-m`.

### Where vmchamp keeps its files

| directory | holds |
|---|---|
| `~/.config/vmchamp` | config, project settings, network rules, custom setups, templates, groups, features, the records of ssh keys (`ssh-keys/`, no secret) |
| `~/.cache/vmchamp` (on a Mac `~/Library/Caches/vmchamp`) | base disks, downloads, logs, the vm tools |
| `~/.local/share/vmchamp` | the machine homes, the root key, the notes of `vmchamp auth` (`auth/`, no secret) |
| `/run/user/UID/vmchamp` (on a Mac `~/Library/Caches/vmchamp-run`) | sockets and locks while machines run, the vmchamp ssh agent; on Linux gone after a reboot |

`XDG_CONFIG_HOME`, `XDG_CACHE_HOME` and `XDG_DATA_HOME` move them when set.
`VMCHAMP_DIR` (an absolute path) puts all three under one directory instead.
With another directory vmchamp sees other projects and machines.
All variables: [environment](environment.md).

### System files

Outside your home vmchamp writes only files of its own, named after it,
and only after a question that says what it writes; `sudo` runs then in
the foreground and asks for your password itself. Without a question
(`vmchamp setup KEY=VALUE`) it prints the command instead.

| file | written by | goes |
|---|---|---|
| `/etc/udev/rules.d/70-vmchamp-usb.rules` | `vmchamp setup`, the USB access rule of a picked device you have no access to ([devices](setup.md#devices)) | by `vmchamp self repair`: the rules no project uses; the file once it holds none |
| `/Library/PrivilegedHelperTools/vmchamp-usbd` and its launchd file in `/Library/LaunchDaemons` (Mac) | the [USB helper](macos.md#usb-devices) | by `vmchamp self repair` |

`vmchamp self status` shows them; `self uninstall` says how to remove
them.

## vmchamp self status

```text
Usage: vmchamp self status [--verbose]

Check the host for vmchamp: the hypervisor, tools, engines, disk use,
machines and leftovers. Exit 1 if a check fails.

Options:
  --verbose   also show what is fine
  -h, --help  show this help

Examples:
  vmchamp self status
  vmchamp self status --verbose
```

Check the host for vmchamp: KVM, the virtiofsd sandbox, Landlock, the
tools, every engine, disk use, all machines, the vmchamp system files
(the USB access rules; a `usb access` row counts those no project uses,
which `vmchamp self repair` removes) and what removed projects left
(and removed setups: their ssh entries and `Include` lines, for `vmchamp
self repair`).
An engine that is installed but not running (one setup shows grey) is
named in the first line as `podman not running`, without a start command.
Each problem comes with a fix. `--verbose` shows what is fine too. It changes
nothing and exits 1 if something fails. On a Mac it checks
Hypervisor.framework and the built-in helper instead of KVM, virtiofsd and
Landlock. Remove what removed projects left with
`vmchamp rm --leftovers`.

## vmchamp self upgrade

```text
Usage: vmchamp self upgrade [--check]

Replace this vmchamp with the newest release. Only a newer release
signed with the built-in vmchamp key is installed.

Options:
  --check     only check for a newer release
  -h, --help  show this help

Examples:
  vmchamp self upgrade --check
  vmchamp self upgrade
```

Install the newest release in place of this vmchamp. `--check` only reports
whether there is one.

- It fetches the latest release's `SHA256SUMS` and its signature
  (`SHA256SUMS.minisig2`, minisign 2 with SLH-DSA) from GitHub. The release key
  is built into vmchamp. `VMCHAMP_UPGRADE_URL` names another source; the
  signature decides either way.
- On a Mac it takes `vmchamp-darwin-arm64` ([macOS](install.md#macos)). A
  release without a build for this system is refused; nothing changes.
- Only a newer version is installed; an older one is refused. A development
  build takes any release.
- The new binary is written beside the old one and renamed over it: all or
  nothing.
- It refuses a vmchamp installed by a package manager (apt, dnf, zypper, rpm, pacman,
  Homebrew, Nix) and names the command that updates it there, e.g.
  `sudo apt update && sudo apt install vmchamp` or
  `sudo dnf upgrade --refresh vmchamp`; the AUR's vmchamp-bin with
  your AUR helper (`yay -Syu`). For `/usr/local/bin` run
  `sudo vmchamp self upgrade`.
- Machines get the new vmchamp at their next start. An older vmchamp does not
  start a machine that a newer one made.

## vmchamp self config

```text
Usage: vmchamp self config [KEY=VALUE... | KEY | --unset KEY]
       vmchamp self config edit

Show or change the vmchamp settings in ~/.config/vmchamp/config.toml.
Without arguments, list every key with its value; KEY alone prints it.

Commands:
  edit  open the file in the editor

Options:
  --unset KEY  reset KEY to its default
  -h, --help   show this help

Examples:
  vmchamp self config
  vmchamp self config user=champ theme=dark
  vmchamp self config --unset user
```

The settings of vmchamp itself apply to every project. They live in
`~/.config/vmchamp/config.toml` (or under `VMCHAMP_DIR` / `XDG_CONFIG_HOME`),
TOML: `key = "value"` per line, `#` for comments. A missing file or key means
the default. An error names the file, the line and the key.

```sh
vmchamp self config                         # list every key, value and meaning
vmchamp self config user                    # print one
vmchamp self config user=alice theme=dark   # set keys
vmchamp self config --unset user            # back to the default
vmchamp self config edit                    # open the file in the editor
```

`self config KEY=VALUE...` checks every value first: one bad value and none is
set. It changes only those keys' lines and keeps comments and order; a new
key goes last. `--unset` removes the key's line. While the file has an error,
start, status and the other machine commands fail.

| key | type | default | meaning |
|---|---|---|---|
| `user` | string | `champ` | the user in every machine, with your uid; not root or a system user. A change makes every machine outdated: the next start replaces it, the home on the host and `/work` stay |
| `virtiofsd_sandbox` | string | `namespace` | the sandbox of virtiofsd, which serves `/work` and the home of vm machines: `namespace` or the weaker `confine` (Landlock and seccomp, no namespaces). Applies at the next start of each vm machine |
| `theme` | string | `auto` | the colors of the network modes: `auto` asks the terminal, or `dark`, `light`. Applies at once; the prompt and login greeting of a machine at its next start |
| `mounts` | list | empty | host directories every machine gets, read-only unless `:rw`; `vmchamp mounts add --global` sets it ([mounts](mounts.md)). A vm takes a change at its next start; a container machine is replaced then (its home and `/work` stay) |

```toml
# The vmchamp settings, for every project: TOML.
user = "champ"
theme = "dark"
```

### AppArmor and virtiofsd

virtiofsd's `namespace` sandbox makes a user namespace. Ubuntu 23.10 and later
restrict those through AppArmor, so virtiofsd needs a profile there.
`vmchamp start` and `vmchamp self status` say when, and write the profile
to the vmchamp cache. Install it once with the line they show:

```sh
sudo cp ~/.cache/vmchamp/vmchamp-virtiofsd.apparmor /etc/apparmor.d/vmchamp-virtiofsd && sudo apparmor_parser -r /etc/apparmor.d/vmchamp-virtiofsd
```

Run it again after moving the vmchamp cache directory. Without root, use
`vmchamp self config virtiofsd_sandbox=confine` instead: a weaker sandbox.

## vmchamp self config edit

```text
Usage: vmchamp self config edit

Open the vmchamp config file in $VISUAL or $EDITOR, else vi. When the
editor closes, report errors and what a change means.

Options:
  -h, --help  show this help

Examples:
  vmchamp self config edit
```

Open the config file in `$VISUAL` or `$EDITOR`, else vi. Without a file it
creates one first, with every key commented out and explained. When the editor
closes it checks the file and, for each changed key, prints the old and new
value and what the change means. On an error, in a terminal, it offers the
editor again; otherwise the file stays as it is. An emptied file gets the
template back: the editor opens again with it, a comment at the top and a
line in the terminal say so, and closing it without a change saves the
template (every key at its default).

## vmchamp self rebuild

```text
Usage: vmchamp self rebuild [--verbose] [DISTRO ...]

Rebuild the base images in use with today's packages, or only those
of DISTRO. Machines stay; their next start asks to update.

Options:
  --verbose   show the full build output
  -h, --help  show this help

Examples:
  vmchamp self rebuild
  vmchamp self rebuild debian fedora
```

A base is the image a machine is made from: one per Linux, user, kind and
timezone, shared by projects. Rebuild each base in use from a freshly pulled
image with today's packages; name distros (e.g. `debian`) to
rebuild only theirs.

No machine changes at once. At the next start vmchamp asks: `y` rebuilds the
machine on the new base (everything except `/work`, and the home if it is on
the host, is lost), `n` asks again next time, `w` waits 7 days.
`vmchamp start --recreate` moves a stopped machine without asking.

## vmchamp self repair

```text
Usage: vmchamp self repair [--yes]

Set up the parts of vmchamp again: vm tools, ssh Include. After asking, remove
the builder vm, the login machine and leftovers (old bases, builds, ssh, USB).

Options:
  -y, --yes   do not ask
  -h, --help  show this help

Examples:
  vmchamp self repair
```

Set up the parts of vmchamp itself again.

- At once: re-extracts and checks the built-in vm tools (QEMU, virtiofsd,
  vhost-device-vsock), and fixes the `Include` line in `~/.ssh/config`
  (at the top).
- The login machine of `vmchamp auth` (`vmchamp-auth`): a question of
  its own, no by default, that names the logins in it (`remove the login
  machine vmchamp-auth and the logins in it (claude, codex)?`); with yes
  its machine, home and settings go. `--yes` removes it too. `vmchamp auth claude login` (or
  `codex login`) makes it anew.
- The builder vm of an earlier vmchamp (`vmchamp-builder-vm`, now
  `vmchamp-builder`), which `vmchamp self status` warns about: a question of
  its own with its size, yes by default.
- After asking (`--yes` skips the question): removes the builder vm, build
  containers left by killed builds, older base images of this setup that
  no machine or container is on (with their features layers; the bases
  `start` and `self rebuild` use stay, and another setup's are never
  touched), on a Mac the linux builds earlier vmchamp versions unpacked
  for their machines (`guest/` in the cache; each upgrade leaves one),
  ssh entries of removed machines, and what a removed setup left in `~/.ssh`: another setup whose
  `VMCHAMP_DIR` (or `XDG_CONFIG_HOME`) was deleted keeps its
  `~/.ssh/vmchamp/setup-<hash>/` and its `Include` line in
  `~/.ssh/config`; both go, and no other line of the file. A setup with
  only its config dir deleted, or one that may only look gone (a drive
  not mounted), keeps them. Without a terminal repair fails before it removes
  anything, unless `--yes`.
- USB access rules no saved project picks any more (in
  `/etc/udev/rules.d/70-vmchamp-usb.rules`): a question of their own,
  `no project uses 1 USB device any more: let sudo remove its rule?`;
  with yes `sudo` rewrites the file (removes it once it holds none) and
  has udev apply it. `--yes` skips the question; `sudo` may still ask
  for your password. Other users' rules stay.
- Never touches your projects, their machines, settings or homes.

## vmchamp self uninstall

```text
Usage: vmchamp self uninstall [options]

Remove everything vmchamp keeps on this host: machines, images, caches,
settings, homes and ssh files. Show what goes and ask first.

Options:
  --keep-homes  keep the machines' homes on the host
  --stop        stop and remove running machines too
  -y, --yes     do not ask
  -h, --help    show this help

Examples:
  vmchamp self uninstall
  vmchamp self uninstall --keep-homes
```

Remove everything vmchamp keeps on this host: the
machines, images and feature layers, the builder vm (an old one too), the cache, the config
(settings, rules, custom setups, features, groups), the data (homes, the root key),
`~/.ssh/vmchamp` and its `Include` line. With `VMCHAMP_DIR` set, those of that
directory, its ssh folder `~/.ssh/vmchamp/setup-…` and its `Include` line
(the vmchamp ssh key too, if nothing else is in `~/.ssh/vmchamp`). The ssh
entries of another setup always stay.

- It lists everything with sizes, then asks you to type `uninstall`. `--yes`
  skips the question.
- It refuses while a machine runs; `--stop` stops and removes them too.
- It stops the vmchamp ssh agent of this setup: no key of `vmchamp auth ssh`
  stays loaded.
- It removes the shell completion that `vmchamp completion --install` set up.
- `--keep-homes` keeps the machine homes. Push a cloned repo first.
- It leaves the vmchamp binary, the containers and images of other setups, an
  AppArmor profile in `/etc`, the USB devices' udev rule (other users
  may have entries there) and the USB helper of a Mac; it prints how to
  remove them.
