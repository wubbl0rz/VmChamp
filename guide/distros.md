# Distros

The Linuxes a machine can run: the setting `distro`, the row `linux` in
[`vmchamp setup`](setup.md). The name in brackets is what the setting holds.

## The Linuxes

| Linux | versions (setting) |
|---|---|
| Debian | 13 trixie (`debian`, the default) · 12 bookworm (`debian-oldstable`) · testing (`debian-testing`) · sid (`debian-sid`) |
| Ubuntu | 26.04 LTS resolute (`ubuntu`) · 24.04 LTS noble (`ubuntu24`) · 22.04 LTS jammy (`ubuntu22`) |
| Fedora | 45 (`fedora`) · rawhide (`fedora-rawhide`) |
| AlmaLinux | 10 (`alma10`) · 9 (`alma9`) · 8 (`alma8`) |
| Arch Linux | rolling (`arch`) |
| CachyOS | rolling (`cachyos`) |

The images are Docker Hub's official ones; CachyOS's come from
`docker.io/cachyos`. On the vm backend each boots its own kernel; Fedora and
AlmaLinux run SELinux enforcing there.

### What the names mean

- `debian`, `debian-oldstable`, `ubuntu` and `fedora` name a role: Debian's
  stable and the one before, the newest Ubuntu LTS, Fedora's release. When a
  new release comes out, a new vmchamp moves them to it, and machines with
  that setting are outdated (see [start](start.md#outdated-machines)): the
  next start replaces them with the new release.
- `ubuntu24`, `ubuntu22`, `alma10`, `alma9` and `alma8` name a version and
  stay on it.
- `debian-testing`, `debian-sid`, `fedora-rawhide`, `arch` and `cachyos`
  follow their rolling branch: what the image has when the base is built,
  then the distro's own updates.

Features name Linuxes by family: `debian`, `ubuntu`, `fedora`, `rhel`
(AlmaLinux) and `arch` (Arch Linux and CachyOS); see
[features](features.md).

## What every machine has

- systemd, sudo (setting `sudo`), an ssh server, your user with `/work` and
  the home from the host.
- Everyday tools under the distro's names: curl, wget, git, vim, less, gawk,
  tmux, htop, jq, unzip, xz, file, lsof, strace, bash-completion, ping, dig,
  nc, ip and net-tools, and fastfetch for the login greeting (not on
  `debian-oldstable`, `ubuntu24` and `ubuntu22`, which have none).
- The host's timezone and locale where the distro has them, else UTC and C.UTF-8.
- The helpers of vmchamp: `vmchamp-info`, `vmchamp-open`, `vmchamp-copy`,
  `vmchamp-forward`, `vmchamp-notify` and `vmchamp-confirm`; see
  [start](start.md#helpers-in-the-machine).

Everything else comes from [features](features.md) or the distro's package
manager.

## Limits

- `arch` and `cachyos` run on x86-64 only; on an arm64 host setup does not
  offer them.
- `alma8` is no vm on a Mac: its arm64 kernel needs 64K memory pages, which
  Apple Silicon does not have.
- `alma8`: the feature `podman` works neither beside `docker` nor in a
  container machine; take `alma9` or newer.
- `alma8` as a vm gets no kernel updates: its kernel package wants 1.7 GB of
  firmware. The others do: [start](start.md#kernel-updates-in-a-vm).
- `alma10`: no feature `desktop` (no X server, not even in EPEL).
- The feature `desktop-gpu` is for `cachyos` as a vm only.
- The container backend shares the host's kernel and needs cgroup v2: a host
  with cgroup v1 is refused (boot it with
  `systemd.unified_cgroup_hierarchy=1`, or take the vm backend).

Setup refuses a combination that clashes, and says why.

## Switching

```sh
vmchamp setup distro=alma9
```

Or in the form, the rows `linux` and its version. Another Linux is a new
machine: `/work` and the home stay (they live on the host), everything else
in the machine is lost, Docker's data too. The form offers to make a running
machine anew right away; a stopped one is replaced at its next start, after asking.
