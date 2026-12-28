# vmchamp on macOS

> **Preview.** macOS support is new. It is less tested and less polished
> than Linux. Please report what breaks.

On a Mac with Apple Silicon and macOS 15 or newer, a machine is a VM of its
own (backend `vm`, the default) or a container in the Linux VM of Colima,
OrbStack or Docker Desktop (backend `container`). To install it:
[install](install.md#macos).

| | vm | container |
|---|---|---|
| runs on | Hypervisor.framework, through libkrun, built in | Colima, OrbStack or Docker Desktop, installed by you |
| kernel | each machine its distro's own | one for all: the engine VM's |
| needs Docker | no: bases build in vmchamp's builder vm | yes |
| read-only mounts | enforced by the Mac, also against root in the machine | bind mounts of the engine VM |
| memory | given back while it runs (balloon) | the engine VM's setting |

## vm machines

### How a vm runs

Machines are VMs on Apple's Hypervisor.framework, through
[libkrun](https://github.com/libkrun/libkrun) 1.19.8. vmchamp itself stays
a static Go program without cgo; each vm runs in a helper of its own,
`vmchamp-krun`, with libkrun linked in. vmchamp carries the helper, as it
carries QEMU on Linux, and unpacks it into its cache.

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
  a flush costs about 0.15 ms. Space that the guest frees (its root is
  mounted with `discard`) goes back to the Mac while the machine runs; the
  file is compacted further when it stops.
- **Kernels:** each distro's own arm64 kernel, unpacked once per base to the
  plain Image that libkrun boots (Ubuntu's gzip and EFI zboot, Fedora's zstd
  zboot, EL's gzip zboot).
- **Nix** (feature `nix`): `/nix` is an ext4 disk of its own, not a folder of
  the home. A Mac's file system ignores case, and common packages
  (`ncurses`, the Linux headers) have files whose names differ only in case.
  The disk is the file `<home>.nix.qcow2` beside the home on the Mac
  (100 GiB for the machine, on the Mac what is used); it stays when the
  machine is rebuilt, moves with `vmchamp move`, counts as part of the home
  and goes with it at `vmchamp rm`. `vmchamp fork` leaves it out: the
  other machine starts with an empty store.
- **The builder vm** is powered off over its ssh: Debian's cloud kernel has
  no driver for libkrun's power button.
- **A reboot inside** ends libkrun's vm; the bridge starts the machine again,
  as it does for containers.
- **Runtime dir:** `~/Library/Caches/vmchamp-run`. macOS deletes what was not
  used for three days from `/tmp` and `$TMPDIR`, pidfiles of running vms too.

### Security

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
- **The machine's screen** (feature `desktop`): the picture goes to the
  viewer as shared memory, keys and the pointer come back over
  `display.sock` (`0600`, in the run folder); the helper accepts only
  connections of its own user.
- **netd and consoled** have no sandbox on macOS.

### Why libkrun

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
build ([build it](install.md#build-it)); the sandbox above; and nine patches.

### Patches to libkrun

In `tools/vmassets-darwin/patches`, each for a fault a machine showed. All
of them would suit libkrun itself.

| patch | without it |
|---|---|
| `boot-seed` | no random numbers at boot: programs hang for minutes, no KASLR |
| `hypervisor-node` | systemd takes the vm for a real machine and skips vmchamp's units: no ssh |
| `power-button` | the button is `KEY_RESTART`: `stop` reboots the guest, or does nothing |
| `shares-stale` | a file replaced on the Mac (git, editors) is "No such file" in the guest for 5 s |
| `shares-symlinks` | `ln` of a symlink links the file it names; attributes of a symlink are those of that file, stopped only by the sandbox when it is outside the share |
| `shares-mode` | files made in the guest are `0600` on the Mac: not executable, git shows them as changed |
| `gpu-2d` | a screen without virglrenderer panics the helper (`SET_SCANOUT_BLOB`) |
| `gpu-damage` | every frame sends the whole screen to the viewer |
| `display-resize` | the viewer's window size never reaches the guest |

## Container machines

vmchamp finds the engine without `DOCKER_HOST`, in this order: Colima's
default profile (`~/.colima/default/docker.sock`), OrbStack
(`~/.orbstack/run/docker.sock`), Docker Desktop (`~/.docker/run/docker.sock`),
then `/var/run/docker.sock`. `DOCKER_HOST` or `VMCHAMP_ENGINE` picks
another. setup lists each app that is installed but not running as grey
`not running` (`Colima not running`), also when another one runs; start
and `self status` name its start command (`colima start`, `orbctl start`
or `open -a Docker`).

- **Colima** (free): `brew install colima docker`, then `colima start`.
- **OrbStack:** at its first start it asks for your password, to install a
  helper of its own (with admin rights, for `/var/run/docker.sock` and its
  network). vmchamp does not need that helper: it takes OrbStack's own
  socket in your home, so you can cancel the prompt.
- **Docker Desktop:** found by its socket; vmchamp does not install or set
  it up. Its licence asks larger companies for a paid plan. Its install
  makes its docker context the current one, so new machines go there even
  with Colima running: `docker context use colima` switches back. A new
  machine names its engine when others answer too, and
  `vmchamp self status --verbose` names them all; a machine stays on its
  engine until `vmchamp setup` moves it.

All container machines share the engine VM and its kernel, as on Linux they
share the host's; files in `/work` belong to you on the Mac, whatever user
writes them.

With the feature `nix`, `/nix` is a volume of the engine
(`vmchamp-nix-…`), not a folder of the home: a Mac's file system ignores
case, and common packages (`ncurses`, `gcc`) have files whose names differ
only in case. The file `<home>.nix.volume` beside the home on the Mac notes
which volume it is. It stays when the machine is rebuilt, moves with `vmchamp
move` and goes with the home at `vmchamp rm`; `vmchamp fork` leaves it out.
On another engine, or after the volume was removed (a reset of Docker
Desktop, `colima delete`), start says that the store is empty: `devbox
global install` in the machine brings back what `devbox global` lists. What
an earlier vmchamp left in `~/.nix` of the home is not used any more and
can be deleted.

## USB devices

A vm machine gets the Mac's USB devices of the setting `devices`, as on
Linux. libkrun has no USB controller, so they come over USB/IP: vmchamp's
USB helper takes a device from macOS (its drivers let go of it) and serves
it on the machine's vsock; in the machine, the kernel's `vhci-hcd` makes
it a USB device again (`lsusb`, `/dev/ttyACM0`, …).

- **The helper** is a root daemon of launchd: `vmchamp setup` asks once
  to install it with sudo (`/Library/PrivilegedHelperTools/vmchamp-usbd`,
  `/Library/LaunchDaemons/vmchamp.usbd.plist`). launchd starts it when a
  machine needs it; it answers only your user. `vmchamp self status`
  shows it; `self repair` removes it when no project has devices, or
  puts in the one of a newer vmchamp; `self uninstall` prints the
  commands that remove it.
- **Choose the devices** in `vmchamp setup`, row `devices`: with the helper
  alone a machine gets none. Those behind a hub are listed too.
  `vmchamp status` says what the machine has of each, or why not.
- **While the machine runs** its devices are its own: macOS sees them
  again when it stops, or when you take the entry out. The disks of a
  stick are unmounted first; one that a program on the Mac uses stays
  there.
- **A board that re-enumerates** (into its bootloader, DFU) is taken again
  at once if its new ids are in `devices` too, before macOS drivers grab
  it.
- **Never:** the Mac's keyboards, mice and other pointing devices, and
  hubs; setup does not list them.
- **Limits:** no isochronous transfers: a microphone, headset or webcam
  shows up in the machine, but without sound or picture (setup says so at
  the device); a vm only (a
  container machine's engine VM has no USB). The machine boots with the
  helper's port only when `devices` was set before its start.

## Editors

`vmchamp-open` and `vmchamp-code`, `vmchamp-zed`, `vmchamp-cursor` and
`vmchamp-jetbrains` in a machine find the editor on the Mac by its command
on the PATH, in Homebrew's folders, or in the app itself in `/Applications`
or `~/Applications`: the app's "install the shell command" is not needed.
A shell alias (`alias code=codium`) does not count, vmchamp runs no shell.

- **VS Code** needs the extension Remote - SSH.
- **VSCodium** opens with `vmchamp-code` when VS Code is not there; it needs
  the extension [Open Remote - SSH](https://open-vsx.org/extension/jeanp413/open-remote-ssh).
- **JetBrains** needs the Toolbox App.

## The desktop

With the feature `desktop`, `start --desktop` opens the machine's desktop
in `vmchamp-gpuview` (built in). A vm machine with Debian or Ubuntu runs it
on its own screen, a virtio-gpu, not over VNC; other distros and container
machines run it in Xvnc, which the same window shows over VNC. Either way
the window's size becomes the desktop's and the guest gets the Mac's
keyboard layout. Closing the window leaves the desktop running;
`start --desktop` opens it again.

The right Option key types the characters it types on the Mac (German:
Option+7 is `|`, Option+L `@`, Option+N and a space `~`), where Linux knows
the Mac's layout; Belgian, Spanish, Polish, Brazilian and Czech have the
PC's characters there. The left Option key is Alt, for the shortcuts of
Linux programs.

The clipboard (setting `clipboard`; `no` turns both ways off):

- **Mac → machine:** Cmd+V, Ctrl+V or Shift+Insert in the window puts the
  Mac's text (at most 1 MiB) into the machine's clipboard, then the key
  pastes it there.
- **Machine → Mac:** what a program in the machine copies (the clipboard,
  not the selection a middle click pastes) reaches the Mac only while the
  window has the keyboard focus; a copy without it is dropped. Text with
  control or invisible characters is refused, as with `vmchamp-copy`.

The Cmd keys act as on the Mac: Cmd+C, Cmd+V and Cmd+X send the copy,
paste and cut keys every Linux program knows (Ctrl+Insert, Shift+Insert,
Shift+Delete; Ctrl+C would stop a program in a terminal), Cmd+A and Cmd+Z
send Ctrl+A and Ctrl+Z, another Cmd+key sends Super+key. Cmd+Q, Cmd+H and
Cmd+W do nothing, so they never quit, hide or close the window by
accident; it closes with its button.

## Not on a Mac

Not possible:

| what | why |
|---|---|
| x86-64 machines | Hypervisor.framework runs the host's architecture only |
| amd64 programs in a machine with Rosetta | Rosetta for Linux works only in Virtualization.framework VMs; libkrun is not one |
| `arch`, `cachyos`, and AlmaLinux 8 as a vm | no arm64 build, or 64K pages, which Apple's CPUs lack ([limits](distros.md#limits)) |
| nested virtualisation on M1 and M2, or before macOS 15 | Apple's limit |
| shares on file systems without file numbers (exFAT, most network shares) | the shares need `/.vol`; start refuses them |
| names in `/work`, the home and mounts that differ only in case | the Mac's file system ignores case by default ([a vm on macOS](mounts.md#a-vm-on-macos)) |

Possible, but missing so far:

| what | instead |
|---|---|
| a full Mac disk pauses the machine until there is space, as QEMU does | the guest gets I/O errors: keep space free (`vmchamp self status` warns) |
| the feature `nix` in a vm machine: its store is on a share, where Nix cannot move its read-only folders | a container machine (`vmchamp setup backend=container`), where it works |
| `vmchamp fork` to another host | not tested yet |
| bash completion with macOS's bash 3.2 | zsh, or a newer bash ([install](install.md#macos)) |
| the e2e suite (`e2e/`) | it reads QEMU's pidfiles and `/proc` |
