# vmchamp on macOS

How machines run as VMs on a Mac, why on libkrun, and what a Mac does not
have. To install it: [install](install.md#macos).

## How a vm runs

Machines are VMs on Apple's Hypervisor.framework, through
[libkrun](https://github.com/containers/libkrun) 1.19.8. vmchamp itself stays
a static Go program without cgo; each vm runs in a helper of its own,
`vmchamp-krun`, with libkrun linked in. `./build.sh` embeds the helper, as it
embeds QEMU on Linux.

- **The helper** reads the vm's spec on stdin and answers on a control socket
  in the runtime dir: status, power button, quit, stats. It takes the place
  of QEMU and its QMP socket.
- **Beside it, as on Linux:** netd (the network modes, port forwards) and
  consoled. The vm's NIC talks to netd in QEMU's stream framing, so netd is
  unchanged.
- **Shares** (`/work`, the home, mounts) are virtiofs inside the helper; no
  virtiofsd. vmchamp opens each folder without following links and hands
  over its file number (`/.vol/<device>/<inode>`), so a folder renamed or
  replaced by a link later is not what the vm gets.
- **Network mode closed:** ssh reaches the guest over vsock, a unix socket per
  port in the runtime dir; no vhost-device-vsock. libkrun's TSI (the guest's
  sockets on the host's network) is off: the guest has no way out but netd.
- **Disks** are the same qcow2 chain as on Linux: base, layer, machine. Writes
  are never unsafe (`KRUN_SYNC_NONE` loses a qcow2's tables at a power-off),
  a flush costs about 0.15 ms. Space that the guest freed goes back to the
  Mac when the machine stops, before it starts and when a feature layer is
  done, not while it runs.
- **Kernels:** each distro's own arm64 kernel, unpacked once per base to the
  plain Image that libkrun boots (Ubuntu's gzip and EFI zboot, Fedora's zstd
  zboot, EL's gzip zboot).
- **The builder vm** is powered off over its ssh: Debian's cloud kernel has
  no driver for libkrun's power button.
- **A reboot inside** ends libkrun's vm; the bridge starts the machine again,
  as it does for containers.
- **Runtime dir:** `~/Library/Caches/vmchamp-run`. macOS deletes what was not
  used for three days from `/tmp` and `$TMPDIR`, pidfiles of running vms too.

## Security

The vm's devices are emulated inside `vmchamp-krun`, so that process is what
a guest could attack. On Linux, Landlock and seccomp confine QEMU and its
helpers; on a Mac:

- **A sandbox (Seatbelt) around the helper:** it denies everything, then
  allows the vm's own disks, shares and sockets. It is needed: libkrun's
  shares on macOS check nothing a guest sends, so `../` and links in names
  are followed. Without it root in a machine could reach every file of the
  user.
- **No foreign libraries:** the helper is signed with the hardened runtime and
  leaves the current folder before libkrun loads `libkrunfw` by its bare
  name (a guest could have put one in the project).
- **netd and consoled** have no sandbox on macOS.

## Why libkrun

The main criterion was parity with the Linux backend. The libkrun column was
tested; the others come from their docs and source.

| Linux feature | libkrun | QEMU + HVF | Virtualization.framework | vfkit |
|---|---|---|---|---|
| shares by virtiofs | yes | no, only 9p | yes | yes |
| read-only shares, enforced by the host | yes | yes | yes | no |
| network closed (ssh over vsock) | yes | no vsock on macOS | yes | yes |
| qcow2 chain base → layer → machine | yes | yes | no | no |
| netd unchanged | yes | yes | no, needs datagrams | no |
| balloon gives memory back | yes | no | no | no |
| nested virtualisation | yes | not checked | yes | no |

- **QEMU + HVF** misses the two features vmchamp is built around: the project
  folder over virtiofs and network mode closed over vsock.
- **Virtualization.framework** is the most mature, but needs another disk
  model and a second link mode in netd, which is security-critical code.
  Inside vmchamp it would also end the static build without cgo.
- **vfkit** has no read-only shares: root in a machine could write every
  mounted folder.

What libkrun costs: a helper built and signed on a Mac, outside the Docker
build ([install](install.md#macos)); the sandbox above; and five patches.

## Patches to libkrun

In `tools/vmassets-darwin/patches`, each for a fault a machine showed. All
of them would suit libkrun itself.

| patch | without it |
|---|---|
| `boot-seed` | no random numbers at boot: programs hang for minutes, no KASLR |
| `hypervisor-node` | systemd takes the vm for a real machine and skips vmchamp's units: no ssh |
| `power-button` | the button is `KEY_RESTART`: `stop` reboots the guest, or does nothing |
| `shares-stale` | a file replaced on the Mac (git, editors) is "No such file" in the guest for 5 s |
| `shares-mode` | files made in the guest are `0600` on the Mac: not executable, git shows them as changed |

## Not on a Mac

Not possible:

| what | why |
|---|---|
| USB passthrough (`devices`) | macOS drivers claim the devices; libkrun has no passthrough |
| x86-64 machines | Hypervisor.framework runs the host's architecture only |
| AlmaLinux 8 as a vm | its arm64 kernel uses 64K pages, which Apple's CPUs lack |
| nested virtualisation on M1 and M2, or before macOS 15 | Apple's limit |
| shares on file systems without file numbers (exFAT, most network shares) | the shares need `/.vol`; start refuses them |
| names in `/work`, the home and mounts that differ only in case | the Mac's file system ignores case by default |

Possible, but missing so far:

| what | instead |
|---|---|
| a machine's disk file shrinks while it runs | it shrinks at `stop` and before a start |
| `vmchamp-notify --popup` | a notice in the Notification Center |
| `vmchamp mounts open` (sshfs) | refused; it would need macFUSE |
| theme `auto` | set `theme` or `VMCHAMP_THEME` |
| a viewer for `start --desktop` built in | `brew install tiger-vnc` |
| macOS releases, `self upgrade` | build it yourself; signing and notarizing need an Apple Developer ID |
| the e2e suite (`e2e/`) | it reads QEMU's pidfiles and `/proc` |

Container machines work on a Mac with Colima or OrbStack (Docker Desktop is
found too, not tested), but they all share that one Linux VM and its kernel. The vm backend
gives each machine its own and needs no Docker: its bases build in vmchamp's
builder vm.
