# vmchamp setup

Ask the project settings again.

## Usage

```text
Usage: vmchamp setup [options] [KEY=VALUE...]

Ask the project settings again, the saved ones as defaults. KEY=VALUE
sets keys without asking; network, auth and a few more apply at once.

KEYS:
  name distro backend arch cpus memory disk nested balloon network
  features mounts devices gpu gpu_memory clone sudo clipboard notify
  auth ssh_keys git_name git_email

Options:
  --save NAME             save the settings and network rules as template NAME
  --from NAME             take those of template NAME; an unknown one lists all
  -y, --yes               do not ask: save without the form
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp setup --from web
  vmchamp setup -m myapp network=filtered features=docker,mise
  vmchamp setup network=internet-until-stop
```

setup shows one form and saves the answers in the project settings file on
the host (`~/.config/vmchamp/projects/`), never in the project. It needs a
terminal; without one, give the settings as
[KEY=VALUE](#keyvalue), or save what it would propose with `--yes`. Timezone and locale are always the
host's. Once saved, it says so and names the file.

### The form

↑↓ choose a setting, ←→ change it; space toggles a yes/no. Only the name is typed (the key
line says "type a value" there); while typing, the line below says what it
takes, Enter takes it. Every other setting changes with ←→ and space only; a
value the steps do not reach (as `cpus=6`) is set with
[KEY=VALUE](#keyvalue). A grey note beside each value says what it means
(`medium` · 4 CPUs, 8 GiB) and follows it as it changes. The arrows beside a
value show which way it can go: the one toward the first or last value is
dim there. The name row shows a cursor: typing renames. Enter goes to the next setting; `advanced …`,
`features …` and `logins …` (the … marks a list of their own) open with Enter only, Enter or
Esc goes back. `custom setup …`, the last row, opens your editor with Enter
([Custom setup](#custom-setup)). In the features list
←→ or space switch one feature on or off; the whole list at once is
`vmchamp setup features=docker,mise` (`features=none`: none). A feature that
cannot be on (as `docker` with sudo no) is greyed out; ←→ on it shows why.

Below the settings are the buttons; ↓ from the last setting (or Enter, Tab)
reaches them, ←→ choose one, Enter presses it:

| buttons | when |
|---|---|
| `[ Save and start ]` `[ Save ]` | the project has no machine yet, or it is stopped: start starts it and opens a shell, as `vmchamp start` (which asks first where it would replace the machine) |
| `[ Save and restart ]` `[ Save ]` | its machine runs and only new sizes (as cpus or memory) need a restart: what runs in it stops, its files all stay; Save is chosen first |
| `[ Save ]` | otherwise; a running machine with another Linux, backend or sudo is asked about after the save, as it is made anew |

The first start of a project without settings (`vmchamp start`, `vmchamp
scratch`) shows the same form with `[ Save and start ]` `[ Save ]`: Save and
start saves and goes on starting; Save saves and ends there, without starting
(exit code 0).

Esc (or Ctrl+C) cancels: nothing is saved, the exit code is 130.

### KEY=VALUE

`vmchamp setup KEY=VALUE...` sets keys of the settings file without the form,
also without a terminal. Values are checked as the form checks them, and
applied as the form's save does: what needs a new machine or a restart is said,
nothing is asked. An unknown key or a bad value is an error; nothing is saved.
A new machine takes the same keys on [start](start.md#the-first-start) and
[scratch](scratch.md): `vmchamp scratch -m try -d network=internet`.

```sh
vmchamp setup cpus=4 memory=8G disk=200
vmchamp setup features=docker,mise          # the whole list; features=none: none
vmchamp setup network=filtered              # a running machine switches at once
vmchamp setup network=internet-until-stop   # only until the machine stops
vmchamp setup -m myapp sudo=false clipboard=no
```

`network=MODE` is saved, and a running machine switches at once where it can;
`network=internet-until-stop` or `all-until-stop` switches a running machine
only until it stops, the setting stays (see [network modes](network.md)). Booleans take `true` or
`false` (also `yes`, `no`). `memory` takes `8G` or `512M` too, the file holds
MiB. Without settings yet, the keys go on top of the proposal the form would
show.

### Templates

A template keeps the settings of a project and its network rules under a
name, to start other projects from:

```sh
vmchamp setup --save web                    # from this project (-m: another)
vmchamp setup --from web                    # the form, filled from it
vmchamp setup --from web --yes              # as it is, without the form
vmchamp setup --from web cpus=8 clone=false # KEY=VALUE wins; no form either
vmchamp start --from web                    # a new project; scratch too
vmchamp setup --from                        # list the templates
```

- **In it:** every setting but those of one project or host: name, mounts
  (the global ones too), devices, ssh keys, the git identity, the engine.
  Nor the [custom setup](#custom-setup). `--save` names what the project has
  of these.
- **The rules** go in as written, groups (`@office`) as groups, without those
  allowed only until the machine stops. `--from` writes them into a new rules
  file. A project that has one keeps it; a hint says so.
- **It must fit.** `--from` refuses, before anything is saved, a template
  this host or project cannot have: a backend, Linux or GPU that is not here,
  more CPUs or memory than the host has, `clone` without a git repo, a
  feature or group that is gone.
- **No link stays.** Changing a template changes no project. `vmchamp status`
  names the one the settings started from.
- On a project with settings, `setup --from` changes the keys the template
  has and says which; `start --from` is for new machines only.
- **Files:** `~/.config/vmchamp/templates/NAME.toml`, with the keys of the
  [settings file](#the-settings-file), `summary` (shown in the list and the
  completion) and `rules`. Edit one by hand, delete it to remove the
  template. Its rules open the network as yours do: read a file you got from
  someone else before you use it.

vmchamp has one of its own, `gpu-desktop`: a CachyOS vm with `gpu=native` and
the feature `desktop-gpu` ([gpu](#gpu)), for hosts with an AMD GPU.

```toml
summary = "web projects"
backend = "vm"
distro = "debian"
network = "filtered"
features = ["mise"]
rules = '''
allow name/https github.com:@https  # code
allow name/https @npm:@https
'''
```

### Settings

| setting | meaning |
|---|---|
| `name` | machine name (ssh host NAME.vmchamp, in another setup NAME.ID.vmchamp); default: the directory name. Unique; fixed once the machine exists |
| `backend` | `vm`: a VM of its own (QEMU, built into vmchamp) that boots the distro's own kernel; `container`: a container of the host's engine (Docker or Podman), for hosts without VMs; it shares the host's kernel |
| `engine` | container only: which engine; ←→ goes through docker's and podman's. One that answers here shows its version and socket. If docker or podman has none that takes container machines, it is grey with why (`not installed`, `not running`, `no access`, or one that cannot: `in its own VM`, `rootful only`, `rootless only`), also when no engine socket is there at all; the line below the form says more, and the form does not save it. A stopped engine shows only `not running`: start it yourself, then run setup again. Another engine makes the machine anew there |
| `linux` | the Linux and its version; see [distros](distros.md). On a Mac with backend `vm`, alma8 is grey (`container only here`) and the form does not save it |
| `size` | vm only: `small` (2 CPUs, 4 GiB), `medium` (4, 8 GiB; default), `large` (8, 16 GiB), `max`. The steps depend on the host: only those that fit it are offered (no `large` on a small host), `max` always |
| `network` | `all`: everything; `internet`: the internet only, no LAN or host; `filtered`: only what you allow (`vmchamp filter`); `closed`: no network. While the machine runs, also `internet (until stop)` and `all (until stop)`: only until it stops, the saved mode stays; each only when it is not the saved mode, neither from `closed`. See [network modes](network.md) |
| `sudo` | `yes`: sudo without a password (default); `no`: no sudo, no root at all (below) |
| `features` | software to install; see [features](features.md) |
| `logins` | the setting `auth`: a tick per tool whose login the machine gets ([vmchamp auth](auth.md)); none by default; no new machine. `claude` and `codex` (both experimental): the login of `vmchamp auth claude` or `vmchamp auth codex`, at once. `ssh`: the keys of `ssh_keys`, through the vmchamp ssh agent (`vmchamp auth ssh add`); the next `vmchamp start` writes it into the ssh entry of the machine. A ticked `claude` or `codex` without a login on the host warns in yellow (`claude: no login yet: vmchamp auth claude login`), and the form saves it: the machine gets the login once there is one |
| `mounts` | more host dirs, live, read-only unless `:rw`; shown only, changed with [mounts](mounts.md) or `mounts=` |
| `devices` | host USB devices the machine gets, live (below); Enter opens the list of the host's devices, typing searches it |

Under advanced (Enter opens it):

| setting | meaning |
|---|---|
| `cpus`, `memory` | vm only: a custom size |
| `arch` | vm only, amd64 Linux hosts: `amd64` (the host's, default) or `arm64`, emulated (below; experimental) |
| `gpu` | vm only, Linux hosts with an AMD GPU: `off` (default) or `native`, the host's GPU ([gpu](#gpu)); locked with the reason where it cannot be. Off takes `desktop-gpu` out |
| `gpu memory` | with gpu `native`: the most GPU memory the machine may take; `default` is a quarter of the host's memory |
| `disk` | vm only: 10 to 2048 GiB, default 100, for the image, packages and Docker's data; the host holds only what is written. A disk only grows: a smaller one is a new machine |
| `git` | take over the host's git identity; default yes |
| `nested` | vm only: VMs inside the machine (nested KVM); the user joins group `kvm`. On a Mac from M3 and macOS 15 on |
| `clone` | `/work` is a git repo of the machine itself (below) |
| `clipboard` | `yes`: `vmchamp-copy` sets the host clipboard with a notification; `quiet`: without; `no`: refused, and the desktop's viewer passes no text between host and machine; applies at once |
| `notify` | `yes` (default): `vmchamp-notify` shows its notices on this host's desktop, or in your ssh terminal; `no`: nothing; applies at once |

`max` is all host CPUs but one and 2/3 of its memory. Containers have no size,
disk or nested. `vmchamp setup balloon=false` (or `balloon = false` in the
settings file) stops returning freed vm memory to the host.

### The settings file

`~/.config/vmchamp/projects/NAME-xxxxxxxx.toml`, TOML, one per project.
`vmchamp setup` writes it; by hand works too (`vmchamp status --verbose`
names it). An error names the file, the line and the key.

| key | type | meaning |
|---|---|---|
| `name` | string | machine name and ssh host |
| `distro` | string | the Linux, as `debian`, `ubuntu24`, `alma9`; all in [distros](distros.md) |
| `backend` | string | `vm` or `container` |
| `arch` | string | vm only: `arm64` on an amd64 Linux host, emulated ([arm64](#arm64-emulated)); written only when not the host's |
| `cpus` | number | vm only: CPUs |
| `memory` | number | vm only: memory in MiB |
| `disk` | number | vm only: disk in GiB |
| `nested` | boolean | vm only: VMs inside the machine |
| `balloon` | boolean | vm only: freed memory goes back to the host; written only when `false` |
| `network` | string | `all`, `internet`, `filtered` or `closed` (`internet-until-stop` and `all-until-stop` are values of setup only, never saved) |
| `features` | list of strings | the features, as `["docker", "mise"]` |
| `mounts` | list of strings | extra host dirs, as `["~/dotfiles", "~/ai/skills:rw"]`; see [mounts](mounts.md) |
| `clone` | boolean | `/work` is a git repo of the machine itself |
| `sudo` | boolean | sudo in the machine; written only when `false` |
| `clipboard` | string | `yes`, `quiet` or `no`; written only when not `yes` |
| `notify` | string | `yes` or `no`; written only when `no` |
| `auth` | list of strings | the logins of `vmchamp auth` the machine gets: `"claude"`, `"codex"` (both experimental), `"ssh"` (chosen keys of the vmchamp ssh agent), as `["claude", "ssh"]`; written only when set; see [auth](auth.md) |
| `ssh_keys` | list of strings | with `auth = ["ssh"]`: the keys of `vmchamp auth ssh add` the machine may use, `"NAME"` or `"NAME:confirm"` (asks before each use); written only when set; read at each use, no new machine |
| `devices` | list of strings | host USB devices, as `["0fcf:1009:A1B2"]` (vendor:product:serial); see [devices](#devices) |
| `gpu` | string | vm only, Linux hosts: `off` (default) or `native`: the host's AMD GPU; see [gpu](#gpu); written only when `native` |
| `gpu_memory` | number | with `gpu = "native"`: the most GPU memory (VRAM and GTT) the machine may take, in MiB, at least 512; default (no line): a quarter of the host's memory. Each GPU machine has its own |
| `git_name`, `git_email` | string | the git identity taken over; `""`: none |

Under `# managed by vmchamp` at the end, vmchamp keeps what it records itself;
setup KEY=VALUE does not set them:

| key | type | meaning |
|---|---|---|
| `engine` | string | container only: `docker` or `podman`, the engine the machine is on |
| `engine_host` | string | container only: that engine's socket, `unix:///…` or `tcp://…` |
| `clone_id` | string | clone only: names the branches `vmchamp pull` fetches into |
| `template` | string | the [template](#templates) the settings started from |

```toml
# vmchamp setup for /home/me/src/myapp; change it with: vmchamp setup
name = "myapp"
distro = "debian"
backend = "vm"
cpus = 4
memory = 8192
disk = 100
nested = false
network = "filtered"
features = ["docker", "mise"]
clone = true
auth = ["ssh"]
git_name = "Me"
git_email = "me@example.org"

# managed by vmchamp
clone_id = "3f9a12c0"
```

### When settings apply

The next start applies most of them.

- No new machine for CPUs, memory, a larger disk, nested and the network mode,
  nor for a vm's mounts or `gpu` (from its next start). The network mode switches a running machine at once,
  except into or out of `closed`. `clipboard`, `notify`, `auth` and the devices apply
  at once (`auth`: `ssh` is in the ssh entry from the next `vmchamp start`; the first
  devices of a vm need a restart: its USB controller; of a container a new
  machine).
- A new machine for another backend, engine, Linux, arch, sudo, clone, features,
  a container's mounts, a smaller disk, a changed `run_layer`, or another
  timezone or locale of the host. For another Linux, backend or sudo,
  setup offers to recreate a running machine right away; for another engine
  it asks to move the machine; for the rest it prints the command that
  applies them.

A mount with `:rw` lets the machine write in a host directory: files the host
runs later (a `.bashrc`, a skill or hook an agent follows, a repo's
`.git/hooks`) may then come from the machine. Read-only ones are safe to read;
see [mounts](mounts.md).

### Linux

`debian` 13 (default), 12, testing, sid · `ubuntu` 26.04, 24.04, 22.04 ·
`fedora` 45, rawhide · `rhel` AlmaLinux 10, 9, 8 · `arch` Arch Linux or
CachyOS (x86-64 only). Images are Docker Hub's official ones; CachyOS's come
from `docker.io/cachyos`. On vm, Fedora and AlmaLinux run SELinux enforcing.
All of them, what each has and their limits: [distros](distros.md).

### Backend vm

A QEMU VM with the distro's own kernel, the default where possible. It needs
`/dev/kvm` and an x86-64 host, no Docker or Podman; QEMU and virtiofsd are
built into vmchamp. Base disks are made in a builder VM. Where AppArmor
restricts user namespaces, see [AppArmor and virtiofsd](self.md#apparmor-and-virtiofsd).

On a Mac it is libkrun instead of QEMU, also built in, and needs Apple Silicon
and macOS 15 ([macOS](install.md#macos)).

### arm64, emulated

Experimental, for testing arm64 builds: `vmchamp setup arch=arm64` makes the
vm an arm64 machine on an amd64 Linux host. QEMU emulates it (TCG), so it
needs no KVM for arm64 and changes nothing on the host, but it is slow:
about 20-30x slower for CPU work, up to ~70x where the host has hardware
(crypto) and for many small steps (measured on an AMD host: a shell loop 22x,
`openssl speed sha256` 20x on big blocks, 86x on small ones, aes-128-gcm
44–67x), and the first start builds the base for a long time. Idle it
costs about 1% of a host core, about 20% with the desktop open. The base
is built in the builder vm, which runs the arm64 steps with qemu-user. USB
devices (`devices`) are not tested on arm64 yet, and `nested` is off
(no KVM inside). A vmchamp built with
`VMCHAMP_NO_ARM64=1 ./build.sh` has no emulator; it greys the row with why.

Refused: backend container, `gpu native`, `nested`, Linuxes without an arm64 image
(`arch`, `cachyos`). `vmchamp ls` and `status` show the arch.

### Backend container

A container on the host's engine, for hosts without VMs. It shares the host's
kernel, takes the host's memory minus 2 GiB (a quarter less on a host under
8 GiB), and has no disk size or nested.

- Supported: rootful Docker and rootless Podman with cgroup v2. Refused:
  rootful Podman, rootless Docker, userns-remap, cgroup v1, engines
  on another host, over TLS or in a VM of their own (Docker Desktop, Colima).
- On a Mac that is different: there Colima, OrbStack and Docker Desktop are
  accepted (Docker Desktop is not tested). The engine runs in one Linux VM,
  and all container machines share its kernel; with vm each has its own.
- A container stays on its engine, whatever `DOCKER_HOST` says. Picking another
  engine in setup recreates the machine there; settings, home and rules stay.
- New user namespaces and kernel keyrings are refused, unless a feature needs
  them (`podman`, `chrome`). `/work` and the home are `nosuid,nodev`.
- The kernel crypto socket `AF_ALG` is refused, as on Docker (CVE-2026-31431
  on unpatched host kernels).
- On rootful Docker, root in the machine is root on the host's files in
  `/work` and the home. Use `sudo no`, rootless Podman or vm to avoid that.
- For strong isolation use vm.

### devices

USB devices of the host (a dev board, an ANT+ stick, a JTAG probe, a
phone for adb) that the machine gets as they are: its programs open them
raw through `/dev/bus/usb` (libusb), as on the host. In the form,
`devices …` lists what is plugged in, yes or no at the left, then name,
`vendor:product`, kind and serial (`s/n`); type to search, space picks
one. If you have no access to a picked device on the host, setup asks
when it saves. The setting keeps
`vendor:product:serial` (`vmchamp setup devices=0fcf:1009:A1B2`,
`devices=none`): a device without a serial is picked only while just one
of its kind is plugged in. On a Mac vm machines get them over USB/IP
([USB devices](macos.md#usb-devices)).

- **Live.** While the machine runs, vmchamp plugs a picked device in when
  it appears and out when it goes, also after a replug. `vmchamp status`
  says per device whether the machine has it, or why not ("not plugged
  in", "no access"). A picked device that is not plugged in is no error.
- **Your access.** The machine gets only devices you may open on the
  host. Most are root's (`/dev/bus/usb/*` is 0664): setup then asks
  `you have no access to the selected USB device yet: let sudo add a
  rule and activate it?`, and with yes writes a USB access rule with
  sudo (`/etc/udev/rules.d/70-vmchamp-usb.rules`, a vmchamp file)
  and has udev apply it. Your user keeps access, also after a replug or
  reboot, and you can use the device on the host too while no machine
  has it. A device without a serial number gets a rule by its model:
  every device of that model then. `setup devices=...` asks nothing and
  prints the commands instead. Serial adapters need group `dialout`
  instead.
- **Unused rules.** Setup and `vmchamp rm` never remove a rule. When
  you unpick a device (or rm its project) and no other project picks
  it, they say so in one line: `hint: the USB access rule for … is
  unused now · vmchamp self repair removes it`. `vmchamp self status`
  counts unused rules (`usb access`), and
  [`vmchamp self repair`](self.md#vmchamp-self-repair) removes them
  after asking.
- **vm:** the machine gets a USB controller (from its next start) and the
  device by an open file vmchamp hands to QEMU; QEMU sees no other
  device. In the machine the device is the user's, also with sudo no.
- **container on rootful Docker:** vmchamp makes the picked devices'
  nodes in `/dev/bus/usb` of the machine, the user's, live; the machine
  cannot make others.
- **container on rootless Podman:** not live. The machine gets the
  devices that are plugged in (with access) when it is made. One plugged
  in later or replugged (its node has a new number then) comes only with
  a new machine: `vmchamp stop && vmchamp start --recreate`; `vmchamp
  status` says so. Once a device it has is unpicked or gone, start
  asks for a new machine too. What you installed by hand outside the home goes
  with the old machine.

The machine has a device raw, as another computer would: pick only
devices you would plug into another computer.

### gpu

`vmchamp setup gpu=native` gives a vm the host's AMD GPU (Linux hosts with
`amdgpu`; experimental): a virtio-gpu with DRM native context, so the
machine's Mesa drives the real GPU (OpenGL and Vulkan), and its screen
shows in vmchamp's viewer ([start --desktop](start.md#the-desktop-of-a-gpu-machine)).
`gpu=off` takes it away again; both from the next start, no new machine.

- **GPU memory:** what the machine allocates on the GPU (VRAM, and GTT:
  host RAM) counts neither to its memory nor to its QEMU. So each GPU
  machine has a budget, `gpu_memory` (`vmchamp setup gpu_memory=8G`;
  `default`: a quarter of the host's memory): an allocation above it
  fails in the machine, the host keeps its memory.

- **Host:** an AMD render node (`/dev/dri/renderD*`, driver `amdgpu`) your
  user may open (group `render`). Without such a node `setup` refuses
  `gpu=native`; without access to it `start` does. Both name what is missing.
  `vmchamp status` shows the setting with its GPU memory budget. With Landlock (Linux 5.13+, active in
  `/sys/kernel/security/lsm`) QEMU runs confined: it writes only its own
  disk and runtime files, reads its base, and opens `/dev/kvm` and that one
  render node. It can still reach your sockets (session bus, ssh agent).
  Without Landlock `start` warns and QEMU runs with seccomp only.
- **Machine:** CachyOS (its Mesa has `amdgpu-virtio`); the feature
  `desktop-gpu` brings the desktop, CachyOS's KDE. Not together with the
  feature `desktop`: they are two desktops, and `start --desktop` shows
  only the GPU one on a GPU machine.
- **Trust:** the machine's programs send command buffers to the host's GPU
  driver. A guest that hangs the GPU can reset it for the whole host. Give
  it to machines you trust.

### sudo no

The user has no way to root: no sudo, no su, no groups sudo/wheel/admin/docker,
and setuid bits are removed. Software comes only from features. Root stays
reachable from the host: `ssh root.NAME.vmchamp`. Changing sudo makes a new
machine.

### clone

For git repos only. `/work` becomes a repo of the machine itself, kept in its
home, so the machine cannot plant git hooks that the host would run. The first
start adds the remote `vmchamp` and pushes the current branch's commits. Get the work
of the machine with [`vmchamp pull`](pull.md); send yours with
`git push vmchamp`. `vmchamp rm` pulls first.

Without clone the machine can write the whole project, `.git` too: hooks
and config (`core.pager`, `core.fsmonitor`, filters, aliases with `!`, ...)
that your own git on the host would run. vmchamp warns of such entries
that are new or changed since the last check: at start, at stop and when
clone is turned on (the first check lists all it finds), and, while the
machine runs, at once with a desktop notice. Turning clone on later keeps
what the machine wrote
before: check `.git` (`git config --local --list`, `.git/hooks`) or clone
the project anew.

### Custom setup

Every project has a custom setup: a shell script of yours for its machines,
in `~/.config/vmchamp/projects/<key>.custom.sh` beside the settings. The row
`custom setup` in the form (`empty` or `edited`) opens it in your editor
(`$VISUAL`, `$EDITOR`, else `vi`). It starts as a template with two empty
functions:

```sh
run_layer() {
	:
}

run_user() {
	:
}
```

Everything goes into these two functions. Outside them only comments and
blank lines are allowed, both must be there, each head `name() {` alone on
its line and its `}` at the start of a line. When the editor closes,
vmchamp checks a copy (this form and `sh -n`) and saves it only if it
passes; else the editor opens again with the error at the top. Closing the
editor without a change keeps the file as it was. An emptied file gets the
template back: the editor opens again with it, a comment at the top and a
line in the terminal say so, and closing it without a change saves the
template. To turn the custom setup off, empty the functions;
`vmchamp rm` removes the file with the project.

- **`run_layer`** runs as root, once, into a cached layer of this project
  on top of the features' layer. It runs with network internet, without
  `/work` and without the home (`HOME` is a temp dir, the directory `/`);
  it must not write to `/home` or `/root`. Install packages here. The
  base has apt's package lists, but they are as old as the base (up to 7
  days), so `apt-get update` first, as the template's example does. A
  changed `run_layer` makes a new machine: start asks first.
- **`run_user`** runs as the user without sudo, in the machine after the
  mounts, in the home, with `/work` and the project network mode. It runs
  at the first start of a new machine and again after it changed. If it
  fails, start warns and runs it again at the next start.

Both get `VMCHAMP_STAGE` (`layer` or `user`), `ID` and `VERSION_ID` (of
`/etc/os-release`), `VMCHAMP_FAMILY` (debian ubuntu fedora rhel arch),
`VMCHAMP_PKG` (apt dnf pacman), `VMCHAMP_KIND` (vm container),
`VMCHAMP_USER`, `VMCHAMP_SUDO` (yes no), `VMCHAMP_PROJECT` and `HOME`. Each
runs with `sh -e`: the first failing command stops it.

With `sudo no`, vmchamp removes sudo, the groups sudo, wheel, admin and
docker, and its sudoers at every start. Everything else `run_layer` sets up
stays as it is.

In the machine the script is `/etc/vmchamp/custom.sh` (read-only);
`vmchamp-info` names it and says how `run_user` went. The whole file, `run_layer` too, is readable there
by everything in the machine: put no secrets in it. `vmchamp status` has a
line `custom` when there is one, and `vmchamp logs --custom` shows the output of both
functions.

### Mirrors

In mode filtered, packages need the mirror group for the Linux of the machine.
`vmchamp filter groups show @debian` lists its hosts; see [filter](filter.md).
