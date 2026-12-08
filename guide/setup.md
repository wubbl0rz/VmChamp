# vmchamp setup

Ask the project settings again.

## Usage

```text
Usage: vmchamp setup [NAME | DIR]

Ask the project settings again, with the saved ones as defaults:
name, backend, Linux, sizes, network, features. The next start applies them.

Options:
  -h, --help  show this help

Examples:
  vmchamp setup
  vmchamp setup myapp
```

setup shows one form and saves the answers in the project's settings file on
the host (`~/.config/vmchamp/projects/`), never in the project. It needs a
terminal; without a form (stdout not a terminal) it asks line by line and
leaves the advanced settings as they were. Timezone and locale are always the
host's. Without a machine yet, it offers to start one.

### Settings

| setting | meaning |
|---|---|
| `name` | machine name (ssh host NAME.vmchamp); default: the directory's name. Unique; fixed once the machine exists |
| `backend` | `vm` (a VM of its own) or `container` (on the host's engine) |
| `engine` | container only: which engine, of those that answer here |
| `linux` | the Linux and its version |
| `size` | vm only: `small` (2 CPUs, 4 GiB), `medium` (4, 8 GiB; default), `large` (8, 16 GiB), `max` |
| `network` | `all`, `internet`, `filtered` or `closed`; see [network](network.md) |
| `sudo` | sudo without a password; default yes |
| `features` | software to install; see [features](features.md) |

Under advanced (→ opens it):

| setting | meaning |
|---|---|
| `cpus`, `memory` | vm only: a custom size |
| `disk` | vm only: 10 to 2048 GiB, default 100; the host holds only what is written |
| `git` | take over the host's git identity; default yes |
| `ssh_agent` | forward the host's ssh agent; default no |
| `nested` | vm only: VMs inside the machine (nested KVM); the user joins group `kvm` |
| `clone` | `/work` is a git repo of the machine's own (below) |
| `clipboard` | `yes`: `vmchamp-copy` sets the host clipboard with a notification; `quiet`: without; `no`: refused |

`max` is all host CPUs but one and 2/3 of its memory. Containers have no size,
disk or nested. `balloon = false` in the settings file turns off returning
freed vm memory to the host.

### When settings apply

The next start applies them.

- No new machine for CPUs, memory, a larger disk, nested and the network mode.
  `clipboard` applies at once.
- A new machine for another backend, engine, Linux, sudo, clone, features, or a
  smaller disk. setup offers to recreate a running machine right away.

### Linux

`debian` 13 (default), 12, testing, sid · `ubuntu` 26.04, 24.04, 22.04 ·
`fedora` 45, rawhide · `rhel` AlmaLinux 10, 9, 8 · `arch` Arch Linux or
CachyOS (x86-64 only). Images are Docker Hub's official ones; CachyOS's come
from `docker.io/cachyos`. On vm, Fedora and AlmaLinux run SELinux enforcing.

### Backend vm

A QEMU VM with the distro's own kernel, the default where possible. It needs
`/dev/kvm` and an x86-64 host, no Docker or Podman; QEMU and virtiofsd are
built into vmchamp. Base disks are made in a builder VM. Where AppArmor
restricts user namespaces, see [AppArmor and virtiofsd](self.md#apparmor-and-virtiofsd).

### Backend container

A container on the host's engine, for hosts without VMs. It shares the host's
kernel, takes the host's memory minus 2 GiB, and has no disk size or nested.

- Supported: rootful Docker and rootless Podman with cgroup v2. Refused:
  rootful Podman, rootless Docker, userns-remap, cgroup v1, remote engines
  (tcp, Docker Desktop, Colima).
- A container stays on its engine, whatever `DOCKER_HOST` says. Picking another
  engine in setup recreates the machine there; settings, home and rules stay.
- New user namespaces and kernel keyrings are refused, unless a feature needs
  them (`podman`, `chrome`). `/work` and the home are `nosuid,nodev`.
- On rootful Docker, root in the machine is root on the host's files in
  `/work` and the home. Use `sudo no`, rootless Podman or vm to avoid that.
- For strong isolation use vm.

### sudo no

The user has no way to root: no sudo, no su, no groups sudo/wheel/admin/docker,
and setuid bits are removed. Software comes only from features. Root stays
reachable from the host: `ssh root.NAME.vmchamp`. Changing sudo makes a new
machine.

### clone

For git repos only. `/work` becomes a repo of the machine's own, kept in its
home, so the machine cannot plant git hooks that the host would run. start
adds the remote `vmchamp` and pushes the current branch's commits. Get the
machine's work with [`vmchamp pull`](pull.md); send yours with
`git push vmchamp`. `vmchamp rm` pulls first.

### Mirrors

In mode filtered, packages need the mirror group of the machine's Linux.
`vmchamp filter groups show @debian` lists its hosts; see [filter](filter.md).
