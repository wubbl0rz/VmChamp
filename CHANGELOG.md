# Changelog

What changed in each release of vmchamp. The newest is on top; entries
under "Unreleased" go into the next release (tools/release.sh names the
section after the version it tags).

## Unreleased

### New

- `vmchamp fork DIR` copies a project into a directory on this host, `--name
  NEW` names the copy (also over ssh and `--from`). More: guide/fork.md.
- A kernel update in a vm (`apt upgrade`, …) takes effect at the next stop and
  start; one that does not boot is given up for the old one. More: guide/start.md.
- `vmchamp logs --console --previous` shows the console of a vm before its last
  start: the kernel's last words after a crash. More: guide/logs.md.
- `vmchamp auth claude status` and `codex status` show the last events of the
  login per machine; `vmchamp auth` names a machine whose bridge does not run
  or that has a login of its own, with the command.
- `vmchamp auth add`, the first start with a login and bash in the machine
  (typing `claude` or `codex`) say when the program itself is missing:
  vmchamp hands over only the login. More: guide/auth.md.
- `vmchamp-code` opens VSCodium when VS Code is not there (extension Open
  Remote - SSH).

### Changed

- Every machine is made anew once, vm and container, at its next stop and start
  (start asks): `/work` and the home stay, the rest of its disk is lost.
- `vmchamp rm --leftovers` and `rm --all` ask before they delete the home of a
  project whose directory is gone; in scripts add `--yes`.
- A machine's network process (netd) runs confined: the part that handles the
  machine's traffic reads no files of yours, starts no program and reaches
  no ssh agent, D-Bus or Docker socket.
- A vm whose network process (netd) dies gets it back by itself within
  seconds, as containers do, without stop and start (Linux).

### Fixed

- `vmchamp stop` of a vm with a desktop (Plasma) could take 60 seconds and end
  it hard; a vm now shuts down whatever runs in it. More: guide/stop.md.
- `vmchamp rm` of a running vm no longer waits for its shutdown; what was written
  to `/work` and the mounts stays.
- `vmchamp rm --leftovers` (since v0.1.0-beta) could delete the home of a
  container machine whose project directory was moved or deleted, without a
  question, while its engine did not answer. Such projects are kept now, also
  by `rm --all`.
- `vmchamp fork` to another host sent the setting `ssh_keys` along, though it
  said `left out`: a key of the same name there could be used by the copy.
- Security (Linux, since beta.4): a GPU machine (setting `gpu`) could write out
  of bounds in its QEMU on the host; virglrenderer gets upstream's fixes.
- Security (since beta.4): a machine could write past the memory of the VNC
  desktop viewer on the host; libvncclient gets upstream's fixes.
- Security (macOS): root in a vm machine could tell through a symlink in a shared
  folder whether a file exists on the Mac (not read it); shares follow no links any more.
- Claude Code asked for a login although `vmchamp auth` had one: `auth add`,
  `setup auth=…` and every start now hand over the current one. More: guide/auth.md.
- A Claude sign-in that Anthropic ended was shown as `not logged in`;
  `vmchamp auth claude login` did nothing when only the token had expired.
- A renewal cut off by the end of a machine could lose the Claude login; a
  bridge that started while the engine was busy never handed a login on.
- A half-written Claude credentials file in a machine is replaced; one that its
  user may not write is said as that.
- `vmchamp auth` names an engine that is not running and how to start it; it
  failed, or called the login machine there `not made yet`.
- A walk over a big directory (`du`, `find`) in a vm no longer ends in "Too many
  open files in system" for the whole share; `vmchamp status` says it if it does.
- A vm that was paused while it uploaded (e.g. the host's disk was full) could
  lose its network until stop and start.
- A script that runs `vmchamp start` no longer hangs on a lock or a pipe that the
  machine's helpers kept open until it stopped.
- `vmchamp fork` wrote the empty parts of sparse files (disk images in a home)
  out in full, so the copy could take far more room than the original.
- `vmchamp rm --leftovers` said `no leftovers` in a directory whose old log
  `vmchamp self status` had just called one.
- Feature docker: if the host uses 10.123.0.0/16, Docker in a new vm could keep
  that range although vmchamp said it moved (a race at boot); the host's was hidden.
- Tab after `vmchamp-forward` sometimes left out a port that something listens on.
- An image build says `building the image: STEP`, no longer `starting its
  container` at each step: one container runs them all.
- macOS: the feature `nix` works, in a vm and in a container; the store starts
  empty (`devbox global install`). More: guide/macos.md.
- macOS: `vmchamp-code`, `-zed`, `-cursor` and `-jetbrains` find the app in
  the Applications folder too, without its shell command. More: guide/macos.md.
- macOS: `ln` of a symlink in `/work` links the symlink, as on Linux.

- `vmchamp filter test NAME` said `denied` though an `ip/` rule lets the name
  through; it now decides as the machine network does, or says `depends`.
- `-m NAME` finds a project with saved settings before its first start too, such
  as a fresh copy of `vmchamp fork --name`; Tab offers it.

### Internal

- Versions: golang.org/x/crypto 0.62.0, go-nfs-client 0.0.1 (refuses oversized
  lengths), the release's Debian image of 2026-12-18.
- `tools/upkeep.sh` lists upstream's commits to virglrenderer and libvncclient
  since the last review; release.sh refuses a bundle without a patch we have.
- Hardening: netd's confined part changes no file modes and forks nothing; what
  it reports is checked; a machine cannot hold up a stop with its kernel.
- Shorter comments; flaky tests TestClipServe, TestStatusFast and TestNoTun fixed.
- The check of the package repos runs without gpg-agent.

## v0.1.0-beta.5 — 2026-12-27

### New

- Setup templates: `vmchamp setup --save NAME` keeps the settings and network
  rules of a project, `--from NAME` (setup, start, scratch) starts another from
  them; `gpu-desktop` is built in. More: guide/setup.md.
- arm64 vm machines on an amd64 Linux host, emulated (`vmchamp setup arch=arm64`, experimental, slow): for testing arm64 builds; the emulator is built in (+19 MB).
- `vmchamp start -- COMMAND` (and `scratch`): start the machine if needed and
  run a command in it instead of the shell, with its exit code. More: `vmchamp start --help`.
- `vmchamp ls` has a `disk` column, containers included; `status` a `disk`
  line with the home on the host. JSON in `unattended ls` and `status`.
- `vmchamp fork --save FILE` exports a project (directory, home, settings,
  rules) to a file, `fork --from FILE [DIR]` imports it (experimental).
- The setup form has a `gpu` row under advanced (`off`/`native`, with
  `gpu memory` below it while native); locked with the reason where a
  GPU cannot be.

### Changed

- Features `desktop` and `desktop-gpu` no longer go together (two
  desktops; `start --desktop` showed only the GPU one): setup refuses the
  pair, the form locks the other.

### Fixed

- The apt and dnf repos get new versions again: they stayed at beta.2, as
  GitHub's check refused the signature format of GnuPG 2.4.9.
- Network mode filtered: the group `@mise` has Sigstore's trust root too, so
  mise can check and install signed tools (`codex`, …).
- Mac desktop window: Option types the Mac's characters (German: Option+7
  `|`, Option+L `@`, Option+N `~`), with the right Option key; the left one
  is Alt. Cmd+C and Cmd+V work in the desktop's terminal.
- The VNC desktop's window (Linux and macOS): Shift and AltGr type their
  characters again; capitals came out small, AltGr+Q as `q`.
- The VNC desktop's window on Linux: dead keys work (German `´` `e` gives
  `é`, `^` and a space `^`); they typed nothing.
- The VNC desktop gets the layout of a Linux host too (it stayed `us`, and the
  first `ü` or `´` was lost), and a held key repeats (Linux and macOS).
- macOS: `vmchamp setup` lists USB devices behind a hub too, and says at a
  device that its audio or video does not work in a vm.
- macOS: a USB stick is unmounted before the machine gets it; `status` says
  `attached` only once the machine has the device, else why not.
- Linux: each `vmchamp-notify` pops up again; the desktop only changed the
  text of the last one without showing it.
- Saturday's login logo (the cat): its zZ stuck out to the right, so the
  week's dots under it were one column off.

### Internal

- vmchamp's own code says GPL-3.0-only everywhere; the viewer's source and
  licence notice said "or later". The viewer programs are the same bytes.
- Live suite: its cap on the kept cache's builder disk works again (it
  looked in the dir of the old builder name); `start -d -- COMMAND` is checked.

## v0.1.0-beta.4 — 2026-12-19

### New

- `vmchamp setup gpu=native` (experimental, Linux, AMD): a vm gets the
  host's GPU; `status` shows it. More: guide/setup.md.
- Feature `desktop-gpu` (CachyOS, gpu=native): CachyOS's KDE Plasma on the
  GPU screen, `start --desktop` shows it in vmchamp's own viewer.
- The GPU desktop takes the host's keyboard layout, follows the window's
  size, and copies and pastes both ways (only while the window has the focus).
- `vmchamp start --desktop` shows VNC desktops in vmchamp's own viewer too;
  TigerVNC is no longer bundled.
- The viewer: Ctrl+Alt+F is fullscreen, where the host's shortcuts go to
  the machine; on a host without GPU (X11 and Wayland) it draws without
  OpenGL, only what changed.
- The VNC desktop's xterm copies to the host with Ctrl+Shift+C only, not
  on every selection.

- **macOS on Apple Silicon** (preview, macOS 15+): `vmchamp-darwin-arm64`
  in each release. vm machines run on libkrun, built in (thanks to thurti
  for PR 29); container machines on Colima, OrbStack or Docker Desktop.
  More: guide/macos.md.

- `start --desktop` on a Mac: every desktop in vmchamp's own window, with the
  host keyboard layout (vm machines on their own screen, the rest over VNC).

- Mac desktop window: the clipboard both ways (copies out only while it has
  the focus) and Cmd+C/V/X/A/Z as on a Mac. More: guide/macos.md#the-desktop.

- macOS: vm machines get the USB devices of `devices` over USB/IP,
  through vmchamp's USB helper (a launchd daemon setup installs with
  sudo). More: guide/macos.md#usb-devices.

- macOS: theme `auto` asks the terminal, as on Linux; without an answer
  it follows the Mac's dark mode.

- macOS: `vmchamp-notify --popup` shows a dialog with an OK button, not a
  notice.

- macOS: `vmchamp mounts open` mounts a dir of a machine with the Mac's
  own NFS client: no sudo, no macFUSE. More: guide/mounts.md#on-a-mac.

- macOS: a vm machine's disk file shrinks while it runs, when the guest
  frees space (not only at `stop`).

- `VMCHAMP_KRUN` names another `vmchamp-krun`, the helper that runs VMs
  on macOS (for development).

### Changed

- On a Mac, `status` and `setup` name the app a container machine runs
  in (`container in Docker Desktop`), with the kernel of the engine VM
  instead of the host's. `ls` names the engine of each machine when they
  are on more than one (also docker and podman on Linux).

- `self repair` on a Mac removes the machines' vmchamp of earlier
  versions, which each upgrade left in the cache.

- On an arm64 host, `distro=arch` and `distro=cachyos` say that they
  have no arm64 image, instead of an unknown name.

- On a Mac, `self status --verbose` says where the engine comes from (a
  docker context) and names other engines that answer, with the switch.

- On a Mac, a new container machine names its engine when other engines
  answer too (Docker Desktop's install makes its context current).

- `vmchamp setup` and `vmchamp self status` list an installed but
  stopped engine too, as `not running`, also when no engine runs at all.
  On a Mac each of Colima, OrbStack and Docker Desktop.

- setup on a Mac: with backend `vm`, alma8 is grey, `container only here`.

- `vmchamp features new` makes the file and opens no editor, with a
  terminal or without: `vmchamp features edit` opens it.

### Fixed

- `start --desktop` on a Mac: a viewer that ends at once is an error with
  what it said; before, no window came up and start said nothing.

- On a Mac, a docker context whose engine is not running at all (Docker
  Desktop quit, its context still current) no longer stops vm builds.

- On a Mac, a vm machine can no longer boot twice: its vm process holds a
  lock on the disk while it runs (libkrun locks none, unlike QEMU).

- A container machine whose network helper fails to start is stopped,
  not left running without it.

- `vmchamp fork` works with a target whose ~/.bashrc prints something,
  and with a RemoteCommand or forwards in your ssh config for it.

- `vmchamp fork --vmchamp ~/path` finds vmchamp in the home on the
  target; the progress moves during a big file too.

- `vmchamp fork` leaves the Claude Code and Codex logins in the home
  out: one login in two machines logged one of them out.

- `vmchamp fork` names the ssh keys that stay here, and says how to
  make a missing parent directory on the target.

- `vmchamp fork` stopped with Ctrl-C leaves no half copy on the target:
  it cleans up at once, also when only the connection closes.

- In a vm machine that runs vmchamp itself, the machine's own USB rule
  has its own file: `self status` no longer flags it as foreign lines.

- `vmchamp start` shows each step while the login machine renews the
  Claude Code or Codex login, and goes on as soon as the new token is there.

- Copies from a machine's desktop (GPU and VNC) are refused when they hold
  terminal control or hidden characters, as `vmchamp-copy` refuses them.

- The desktop viewer refuses desktop sizes and updates from the machine that
  are too big, instead of taking the memory for them.

- macOS: symlinks in the project share can no longer point Mac programs
  outside the project, and the share keeps running when file handles run out.

- macOS USB: a machine can no longer hang vmchamp's USB helper or fill its
  memory; its error text is cleaned before `vmchamp status` shows it.

- gpu=native: the machine's QEMU can no longer write the machine's state
  file (machine.json), only its own disk and runtime files.

- The vm bundle and the Linux desktop viewer take GLib 2.90.3 (security
  fixes in GIO and GDBus).

- `setup features=desktop-gpu` works on a gpu=native machine and beside
  gpu=native, in any order; it was refused as if there were no GPU.

- `vmchamp status` says when the container engine answers too late for its
  checks (tun, SELinux, AppArmor, rootful) instead of leaving them out.

### Internal

- vmchamp-gpuview connects to the VNC socket itself: libvncclient's connect
  cut the socket path's last byte on macOS.

- e2e: main machines leave two slots for the stories beside them and the
  isolated story takes its two machines at once; VMCHAMP_LIVE_MACHINES
  below 3 is refused (5 machines deadlocked the nightly); "writes
  nothing" checks ignore another machine's ssh config being written.

- tools/gpuview-test/clipfocus.sh finds the viewer by the start of its
  title again (it goes on with the fullscreen key).

- macOS hosts: process checks, runtime dir and the machines' vmchamp per
  arch behind per-OS code; engines found on a Mac (Colima, OrbStack,
  Docker Desktop), notices through osascript; Linux unchanged.

- Unit tests keep out of the user's cache and runtime dirs (macOS too).

- THIRD-PARTY-GO.txt lists the Go modules of the macOS binary too (one
  list for linux/amd64 and darwin/arm64).

- The macOS bundle's THIRD-PARTY.txt carries krun-rutabaga-gfx's own
  BSD-3-Clause licence; THIRD-PARTY.md names SDL3 and libvncclient.

- The Linux bundles carry THIRD-PARTY.txt with the licence text of every
  part; release.sh refuses viewer and macOS bundles older than tools/gpuview.

- Fuzz targets for the parsers new since beta 3: NFS, clipboard frames,
  keyboard layouts, USB/IP, ioreg, the krun display and usbd requests.

- Go modules golang.org/x/crypto, image, net, sys, text updated (no
  security fixes); tools/upkeep.sh scans the binaries when govulncheck
  ./... fails on a newer Go.

- Tests: the auth and kvm unit tests no longer depend on timing or on
  programs installed on the host.

- vmchamp-gpuview --dump-frame (tests only): frames drawn without GL are
  written upright.

- Bundles for beta 4 recorded once (Linux vm + viewer, macOS); Alpine 3.25.1;
  tools/qemu-static/build.sh sends third-party.sh and the licence texts.

## v0.1.0-beta.3 — 2026-12-16

### New

- `vmchamp auth codex` (experimental): log OpenAI's Codex CLI in once
  and reuse the login in your machines. More: `vmchamp auth --help`.

- A machine may have up to 10 asks for network rules open at once; you
  decide them together in `vmchamp filter`. More: guide/filter.md.

- `vmchamp unattended status` has `asks_open`: how many asks from the
  machine wait for you.

- guide/install.md (`man vmchamp-install`): the binary, the apt and dnf
  repos and the AUR on one page.

- `vmchamp start` and `vmchamp scratch` take KEY=VALUE and `-y` for a
  new machine, also without a terminal. More: `vmchamp start --help`.

- `vmchamp auth claude` (experimental): log Claude Code in once and
  reuse the login in your machines. More: `vmchamp auth --help`.

- `vmchamp auth ssh`: the vmchamp ssh agent gives a machine only the
  keys you chose, and asks first if you want. More: guide/auth.md.

- setup has a row `logins` for the setting `auth`: a tick per tool, and
  a warning for a tool without a login. More: guide/setup.md.

- Filter groups `@codex`, `@codex-run` (the model only) and
  `@antigravity`: what the CLIs of OpenAI and Google need, no telemetry.

- `vmchamp mounts open <Tab>` completes the machine path, always
  absolute. More: guide/mounts.md.

### Changed

- `vmchamp rm --all` removes only projects and scratch machines: the
  builder vm, base disks and base images stay (`vmchamp self uninstall`).

- The login machine is `vmchamp-auth`, run by vmchamp alone; `vmchamp
  self repair` removes it. More: `vmchamp auth --help`.

- The builder vm is `vmchamp-builder` (set up anew once); `vmchamp self
  repair` removes the old `vmchamp-builder-vm`.

- The setting `ssh_agent` is gone: give a machine chosen keys with
  `vmchamp auth ssh add`. More: `vmchamp auth ssh --help`.

- setup: the engine row always has docker and podman; one that cannot
  be used is grey and says why. More: guide/setup.md.

- Messages, help and guide have no 's on thing words any more ("the
  project machine"): scripts that match messages may need the new text.

- A denied ask may be asked again after 5 minutes (was an hour). The
  agent is still told not to ask again in other words.

- A vm machine starts faster: sshd is up about 0.8 s sooner, and start
  notices sooner that the machine answers.

- Every machine is made anew once at its next start; `/work` and the
  home stay.

- Help, guide and skills brought up to date (`self repair --help`,
  `setup --help`, the host skill).

### Fixed

- A base build in one setup (VMCHAMP_DIR) no longer untags another setup's
  base; `vmchamp self repair` removes old bases no machine uses.

- `vmchamp self status` no longer warns about old base images right after
  `self rebuild`: only the current bases count; older ones show apart.

- `vmchamp auth` with a machine that still runs from before an upgrade: no
  "unknown tool" any more. It says that the machine needs one restart.

- A machine that was paused, also a vm QEMU paused on a full host disk,
  could be neither stopped nor started: `stop` ends it, `start` continues it.

- Container machines: `podman run` in the machine no longer fails now
  and then with "crun: controller pids is not available".

- Container machines belong to one setup: setups that share a Docker or
  Podman see only their own machines. More: guide/start.md.

- setup: the count beside `features …` (`1 of 8`) stands in the column
  of the notes of the other rows; it stood right after the value.

- The desktop wallpaper shows the current mascot (it had an old
  drawing).

- `vmchamp filter`: the groups editor crashed on `e` after Esc out of a
  new entry at the end of a group.

- `vmchamp filter`: Tab (and →) after a word with a non-ASCII letter
  (ü, 日) mangled the rule or entry being typed.

- `vmchamp filter`: a view ended from outside no longer reports
  "program was killed: context canceled".

- `vmchamp mounts close <Tab>` in zsh inserted `\~/dir`, which close did
  not find; `mounts close` and `mounts open` now take a literal `~/`.

- Feature nix: a shell in a fresh home no longer prints `.hooks.sh: No
  such file or directory` before devbox global is first used.

- A setup whose `VMCHAMP_DIR` was deleted left its `Include` line and
  dir in `~/.ssh`: `vmchamp self repair` removes them after asking.

- `vmchamp self status` said "2 ssh entrys".

- vm machines: a `git status` in the machine right after a commit on
  the host no longer writes the old git index back over the new one.

- Two setups with their own `VMCHAMP_DIR` and one `XDG_RUNTIME_DIR` no
  longer take the running builder vm of the other for their own.

- `ssh NAME.vmchamp` to a vm machine started with its own
  `XDG_RUNTIME_DIR` said "is not running" from any other environment.

- Durations read `2m` and `1h`, no longer `2m0s` and `1h0m0s` ("ready
  in 2m").

### Internal

- Release tooling: the commands to paste (minisign, gpg, publish) are
  readable blocks, one step a line, that stop at the first failure.

- Release tooling: repo.sh takes an InRelease from GnuPG 2.4.9 (an
  empty line before the signature).

- `engine.ExecOptions` has `Stdin` for every backend (it was for the
  ssh of a vm only).

- The build tag of the live suite is `e2e` (was `vmlive`; it runs
  containers too): `go test -tags e2e ./e2e/`.

- `TestForkInProcess` checks for an `engine =` line, not the word
  "engine" anywhere (it failed with "engine" in TMPDIR).

- `go test ./...` keeps out of the user dirs; the e2e run removes its
  runtime dirs and pulls its test images from mirror.gcr.io.

## v0.1.0-beta.2 — 2026-12-12

### New

- `vmchamp help --guide` shows the whole guide at once in a pager: a
  contents list, then every page, rendered as man pages (`man` picks the
  pager: `MANPAGER`, `PAGER`, less). Without `man` it shows the Markdown
  through `PAGER` or less.

- New guide page `distros` (`man 7 vmchamp-distros`): every Linux a
  machine can run with its setting name, what the names mean, what every
  machine has, the limits per distro, and switching.

- `vmchamp-info filter test -v` and `vmchamp-info filter blocked -v` in
  the machine also print each rule to ask for as the host command, alone
  on its line so a triple-click copies exactly it, the label on the line
  above; it names the machine (`-m`), so it works in any folder:

  ```text
  on the host:
  vmchamp filter add -m myapp "allow name/https @pypi:@https"
  ```

  (machines are replaced once: MachineRev 29)

- **An agent in the machine can ask you for a network rule.** In mode
  filtered, `vmchamp-info filter ask "allow name/https @pypi:@https" --why
  "pip install" [--wait]` sends an ask to the host (`--status` shows what
  became of it, `--json` for agents). No notice is sent for now: the
  agent tells you in its reply, `vmchamp status` and `ls` show it, and
  you decide in the filter view, where the ask is on top of what was
  blocked with the agent's reason marked as its words: allow until the
  machine stops (noted `asked by app · until stop`, taken out again at the
  stop), allow always (`asked by app`), or deny (`d`). 🔐 Only narrow
  rules (names, `*.name`, name groups); `*`, networks and groups such as
  `@internet`, `@lan`, `@host`, `@private` are refused without asking you.
  One ask at a time, a denied rule not again for an hour, the reason cut
  and cleaned of control and invisible characters; the machine never adds
  a rule itself, and asks go over the existing channel of `vmchamp-info
  filter`, nothing new is opened. Both skills know it.
- **A desktop for a machine: feature `desktop` and `vmchamp start
  --desktop`.** The built-in feature `desktop` (vm and container, every
  distro but AlmaLinux 10) puts Xvnc, IceWM, an xterm and vmchamp's
  wallpaper into the machine's feature layer. `vmchamp start --desktop`
  opens it in a VNC viewer window beside the ssh session, `start -d
  --desktop` the window only (no terminal needed), `--desktop
  --no-viewer` only forwards it to a socket on the host until Ctrl+C;
  `scratch` takes the same options. Closing the window keeps the shell
  and the other way round; the desktop runs until the machine stops.
  🔐 No TCP port anywhere: Xvnc listens on a 0600 Unix socket in the
  machine (it stops again should anything listen on its TCP ports),
  ssh forwards it to a 0600 socket in a 0700 dir on the host, and the
  viewer opens that. In the machine `vmchamp-desktop start|stop|status`
  runs it (`DISPLAY=:20` for programs on it); for programs on the host
  `vmchamp unattended desktop` starts it, holds the forward and prints
  the socket as JSON. The viewer: `VMCHAMP_VNCVIEWER`, else vmchamp's own
  (built in), else the host's `vncviewer`. Both skills know the desktop.
- The login greeting shows the week under its logo: a dot per day, the
  days so far filled (Monday one, Sunday all seven).

- **`vmchamp mounts open` and `close`**: a directory of a running machine
  on the host with the host's sshfs (`vmchamp mounts open ~/src
  ~/mnt/src`), over vmchamp's own ssh entry. The machine serves the
  files, so it is mounted with `transform_symlinks` and `contain_symlinks`
  (a warning where the host's sshfs lacks it), `nosuid`, `nodev`,
  `noexec` and `idmap=user`. `vmchamp mounts` lists both ways ("into the machine",
  "from the machine"), `status` shows the open ones, `stop` and `rm`
  close them first (a busy one lazily).
- **A logo of the day** in a machine's login greeting: one per weekday
  (coffee, medal, podium, terminal, the cup on Friday, a sleeping cat,
  a cat in a box), a Christmas tree on the four Advent Sundays, a cake on 06.12. (the
  first beta's birthday), a gift from 24. to 26.12., fireworks at the
  year's turn, a heart on 14.02. and a ghost on 31.10. By the date of
  the login, the same on every machine that day. `vmchamp --help` keeps
  the cup.
- **USB devices in a machine** (setting `devices`): `vmchamp setup` lists
  the host's USB devices to search and pick; the machine gets them raw
  (`/dev/bus/usb`, libusb), live, also after a replug. vm: a USB
  controller and the device by an fd vmchamp hands to QEMU; container on
  rootful Docker: its node, made live; on rootless Podman: the devices
  plugged in when the machine is made (a replug needs `vmchamp start
  --recreate`). A device you have no access to on the host is not
  passed: setup asks `you have no access to the selected USB device
  yet: let sudo add a rule and activate it?` (a USB access rule in
  `/etc/udev/rules.d/70-vmchamp-usb.rules`). Setup and `vmchamp rm`
  never remove a rule; when one becomes unused they say so in a hint
  line, `vmchamp self status` counts unused ones (`usb access`) and
  `vmchamp self repair` removes them after its own question.
  `vmchamp status` says per device whether the machine has it (no
  desktop notice: a device the machine cannot take yet shows there).
- **Built-in feature `nix`**: Nix and devbox for the machine's user, on
  vm and container, without a root daemon. The store lives in the
  machine's home (`~/.nix`, mounted on `/nix`), so what you install with
  `nix profile`, `nix shell` or `devbox global add jq@1.7.1` is still
  there when the machine is made anew. Nix is pinned (2.36.0, sha256
  checked); packages come from cache.nixos.org with its signatures
  required; devbox is nixpkgs' build, without telemetry, from a pinned
  nixpkgs release (sha256 checked). Network mode
  filtered: the group `@nix`. See the guide's features page.
- **Custom setup per project**: `vmchamp setup` has a row `custom setup`
  that opens a script of yours in the editor
  (`~/.config/vmchamp/projects/<key>.custom.sh`). Its `run_layer` runs as
  root once into a cached layer of the project on top of the features'
  layer (install packages there); a change makes a new machine, after
  asking. Its `run_user` runs as you in the machine at its first start and
  after a change, with `/work` and the home. vmchamp checks the file when
  the editor closes; if it does not pass, the editor opens again with the
  error at the top. `vmchamp
  status` and `vmchamp-info` show it, `vmchamp logs --custom` its output;
  `rm`, `move` and `fork` take it along. The whole file is readable in
  the machine: no secrets in it. See the guide's setup page.
- **Feature scripts get `VMCHAMP_FAMILY`, `VMCHAMP_PKG` and
  `VMCHAMP_KIND`** (debian ubuntu fedora rhel arch; apt dnf pacman; vm
  container) besides `VMCHAMP_USER`, `ID` and `VERSION_ID`. Features'
  layers are built anew once.
- **`vmchamp-notify --popup TEXT`** (experimental) shows the text in
  vmchamp's own window with an OK button: on the X display of your ssh
  login to the host used last, else of `vmchamp start`, also through
  several ssh hops with trusted X11 forwarding (`ssh -Y`); `ssh -X` hides
  what it draws with, and the bridge log says to use `-Y`. If no window
  shows, the text goes out as a notice; one window per machine at a
  time. Machines are replaced once (the new option).
- **`vmchamp mounts add DIR`** gives the project's machine more host
  directories, such as a dotfiles repo or a directory of skills, beside
  `/work` and its home; `--global` gives them to every machine (`mounts`
  in vmchamp's config), `vmchamp mounts rm DIR...` takes them off and
  `vmchamp mounts` lists them. They are live (the machine sees the host's
  directory as it is) and read-only: the host refuses the writes (virtiofsd
  serves a vm read-only, a container gets a read-only bind), root in the
  machine cannot write either. `--rw` lets the machine write, after a
  warning and a question (`--yes` without a terminal). Each lands under
  `/vmchamp/host` at its host path (`~/dotfiles`:
  `/vmchamp/host/home/you/dotfiles`). A directory with keys or tokens
  warns and asks too, also when a symlink leads there: `/`, your home,
  `~/.ssh`, `~/.gnupg`, `~/.minisign`, all of `~/.claude` or `~/.config`,
  vmchamp's own directories. A rw directory may lie in a read-only one;
  files and the project are refused. A vm takes a change at its next
  start, a container is replaced then. `vmchamp setup` shows them and
  takes `mounts=`, `vmchamp status` and `vmchamp-info` in the machine
  list them, completion knows them. A missing directory makes start
  fail, naming it.

- **`vmchamp logs` of several machines**: `-m` more than once, or
  **`--all`** for every machine. `vmchamp logs -f -m web -m api` interleaves
  their lines, each after the machine's name in its own colour (plain with
  `NO_COLOR`), then the log's name; it ends when the last of them is
  removed. `vmchamp logs -f --all` follows every machine, stopped ones too,
  and those made later, until Ctrl+C. Without `-f` they come one after
  another, each under a heading; `--path` lists all their paths. `--raw`
  takes one machine. Completion offers `-m` again for logs, without the
  names already given, and `--all`.
- **`vmchamp start --no`** and **`vmchamp scratch --no`** answer no to each
  question: the machine stays as it is (an old base, a newer base, an
  outdated machine), and start prints the command that would change it.
  Also without a terminal; `--yes` with `--no` is an error.
- The shell completion of **`vmchamp setup memory=`** and **`disk=`**
  offers sizes (CPUs 1, 2, 4, 6, 8, 12, … up to this host's, memory up
  to the most this host allows, disks from 50G to 250G); `cpus=`, `memory=` and `disk=` offer the saved value first.
- **.deb and .rpm packages**: each release has `vmchamp_X.Y.Z_amd64.deb`
  (Debian 12 and newer, Ubuntu) and `vmchamp-X.Y.Z-1.x86_64.rpm` (Fedora,
  RHEL and AlmaLinux 9 and 10), in its `SHA256SUMS`: the binary in
  `/usr/bin`, the bash, zsh and fish completions, the licence files; Docker
  or Podman suggested. An apt and a dnf repository on GitHub Pages carry
  the newest three, signed with a key of their own; the install steps are
  in the README. `vmchamp self upgrade` leaves a vmchamp from these packages
  alone and names the apt or dnf command that updates it.
- **`vmchamp completion --path FILE`** prints a script that runs the
  vmchamp at `FILE` (absolute) instead of the one printing it; the .deb
  and .rpm completions run `/usr/bin/vmchamp`, not the build path.
- **Man pages** in the .deb, the .rpm and the AUR package: `man vmchamp`,
  `man vmchamp-COMMAND` for each command (its subcommands are sections
  of it, as in `man vmchamp-self`) and `man vmchamp-environment`. They
  are the guide's pages, written by the binary itself, so they match the
  installed vmchamp.
- **`vmchamp-notify`** in a machine shows a short notice to you:
  `vmchamp-notify build done`, or from an agent's hook
  (`vmchamp-notify --title claude 'needs input'`; the machine skill has
  the hook snippets). It goes to your desktop's notification server
  (D-Bus), else as OSC 777 to the terminal of your ssh login to the host
  that you used last (past tmux or herdr on the host), else to your ssh
  login terminal in the machine. The title is always `vmchamp · NAME
  (machine)`, so it never looks like vmchamp's own notices;
  the text is plain, at most 200 characters; 5 at once, then one every
  5 s. It always exits 0 once handed over (safe in hooks); `--test`
  prints the way it went. `vmchamp-notify -` reads the text from stdin
  (`make 2>&1 | tail -1 | vmchamp-notify -`): the first 4 KiB, what comes
  in 5 s, lines joined; empty stdin shows nothing. The new setting **`notify = no`**
  (`vmchamp setup notify=no`) turns a machine's notices off, at once.
  The notice of `vmchamp-copy` takes the same way now, so it also
  reaches you over ssh; `notify-send` is no longer used. Machines are
  replaced once at their next start (asked); /work and the home stay.
- **A warning about `.git` entries a machine could have planted.** Without
  the setting `clone` the machine can write the project's `.git`, and your
  own git on the host runs hooks and programs its config names. `vmchamp
  start` (before the session), `vmchamp stop` and turning `clone` on now
  scan `.git` (config, config.worktree, included files, submodules, hooks
  but `*.sample`, `info/attributes`) and warn of entries that are new or
  changed since the last scan: file, key and the start of the value. The
  first scan lists all it finds, once. While the machine runs, its host
  helper watches `.git` (inotify, and a rescan every 30 s) and shows a
  desktop notice at once, at most one per 10 s, with a line in its log;
  what no notice told yet (still waiting at stop, or no desktop to show
  it) is said by stop, and start checks before the helper starts.
  `vmchamp unattended status` has the field `git_risky`.
- **Allow a group from the groups view.** In a project's filter view,
  `a` on a group (`@` from the rules) adds the rule that allows it to
  this project's rules (`allow name/https @GROUP:@https`, an address
  group `allow ip/tcp @GROUP:@allports`) and shows the rules with it
  chosen; a commented-out suggestion of the template is turned on
  instead. Save with `Ctrl+S` as usual.

### Changed

- `vmchamp help` takes only `--guide`: a command's help is its `--help`
  (`vmchamp start --help`), `vmchamp help start` is an error. `vmchamp
  help --help` shows help's own page, and `vmchamp help <TAB>` offers only
  `--guide`.

- `vmchamp --help` lists `help` itself (with `--guide`) and no longer the
  `VMCHAMP_DIR` environment line (it is in the guide, environment page).

- `vmchamp status` in a folder with no settings and no machine says just
  that: `NAME  no machine yet` and one hint, `vmchamp setup, or vmchamp
  start`, without the empty ssh, forwards, usage and image rows. With
  `--verbose` its files block lists only the files there are (the config,
  the builder's logs, the cache) and notes that the project's files are
  made at its first start, instead of a row of "(none yet)" each.

- **Another setup's machines have ssh names of their own:
  `ssh NAME.ID.vmchamp`.** A setup under `VMCHAMP_DIR` or another
  `XDG_CONFIG_HOME` puts its ID (the first 4 characters of its
  `~/.ssh/vmchamp/setup-…` folder) in the middle of its machines' aliases
  (`root.NAME.ID.vmchamp`, `open.NAME.ID.vmchamp`), so `ssh NAME<Tab>`
  still completes. The default setup stays `ssh NAME.vmchamp`. The same
  project name in two setups is now two hosts: no setup's machine hides
  another's, the "reaches another setup's NAME" warning at start is gone,
  and the order of the setups' `Include` lines in `~/.ssh/config` no
  longer matters (`vmchamp self repair` leaves it). Start, `vmchamp
  status`, `unattended status` (`ssh.aliases`), the setup form and
  `vmchamp-info` in the machine show the alias. Such a setup's entries
  get the new names at the next start.

- **`vmchamp filter blocked` is gone** (with `--follow`, `--clear`,
  `--recent`, `--since`, `--kind` and TEXT). What was blocked is the
  filter view's blocked pane (`vmchamp filter`, live); scripts and agents
  on the host use `vmchamp unattended blocked` (JSON, with `--recent`,
  `--since`, `--kind`, `--events`). The record is cleared with `x` in the
  blocked pane, after a short question. `vmchamp-info filter blocked` in
  the machine stays.

- `vmchamp filter add` needs a RULE: without one it is an error that
  points at `vmchamp filter`, which picks from what was blocked (it no
  longer opens the filter view itself, in a terminal or not).
- In a project's groups view a new group is `n` (`a` allows the group
  now); the global groups view (`vmchamp filter groups`) keeps `a`.

- Setup form: features comes after mounts (the lists together), and the name row shows a cursor (▏) when chosen: typing renames.

- A new custom setup's template is short: two lines on top, one per function; the details are in the guide.

- **Filter view keys**: every key now shows under the lists, always (two
  lines at 80 columns); `?` is gone. Save is **Ctrl+S** (`S` no longer
  saves, also not in the save question). `@` switches between the rules
  and the groups from anywhere, also from a group's entries; the key line
  says where it goes. Page Up and Page Down move a page in every list and
  in the suggestions. Lists that scroll show a scrollbar on their right
  border instead of a "… N more" line; the group suggestions while
  editing a rule have one too.
- **Allow a group from what was blocked**: in the filter view, a blocked
  name that is in a group (e.g. files.pythonhosted.org in `@pypi`) shows
  the group as a tag, the names of one group together, and Enter asks:
  allow the group (picked) or only that name.

- A feature that needs `/dev/kvm` says it needs "nested on" ("feature
  vmchamp needs docker or podman, or nested on", "a vm with nested on"),
  so it reads as the setting to turn on, in setup's form and at start.
- **Shorter messages around start, stop, rm, move and fork**: one reason
  and one fix each, the command to run on a line of its own where there
  is one, paths with `~`, no how-to for what you know (`export PATH`,
  `mkdir -p`). start without a terminal names `vmchamp start --detach`;
  move asks "Move app?" first.
- **The fix of an error is a line of its own for any command** (`sudo
  …`, `git …`, `mkdir …`, not only `vmchamp …`), in cyan, a dim `· aside`
  after it. A question without a terminal says `no terminal to answer:
  <question>` and `pass --yes` on the next line.
- **start stops when the host side of `vmchamp-open` and co. does not
  start** (it warned before):
  without it `vmchamp-open`, `-forward` and `-notify` fail. The machine
  keeps running.
- The first `.git` check of a machine made just now records the repo's
  own hooks (husky's, say) without a warning; later changes warn as
  before.
- `vmchamp status` on a kernel older than 5.15 says only that vmchamp
  needs Linux 5.15 or newer, no longer which kernel features it lacks.
- Setup's texts are shorter: the built-in features' summaries fit the
  setup form and `vmchamp features` (no more cut off with "…"); a
  feature that does not fit says why in one line ("feature docker does
  not fit a container with debian: vm only: in a container take
  podman"), and `start` names `vmchamp setup` below it; clearer notes
  and errors for memory, disk, name, clone and the sizes of a container.
  A feature's summary is no longer part of its cache key: a new text
  builds no new layer (this once, machines with built-in features are
  made anew at their next start).
- `vmchamp features delete` takes `-y`/`--yes`; without a terminal and
  without it, it fails naming `--yes`.
- `vmchamp setup` has no line mode any more: where the terminal cannot
  draw the form (`TERM=dumb`, e.g. a shell in an editor) settings come
  as `KEY=VALUE` (`vmchamp setup network=all`), as without a terminal.
- In `vmchamp setup` the notes have more room.
- **Shorter, plainer messages** in `ls`, `status`, `logs`, `filter`
  (and its view), `self` (status, config, upgrade, repair, rebuild,
  uninstall), `mounts`, USB devices, `completion`, `skill`, `unattended`
  and the helpers in a machine (`vmchamp-info`, `-open`, `-forward`,
  `-copy`, `-notify`): no internal names (bridge, netd, vsock), each
  problem says the one thing to do with the command first, `(none yet)`
  for what is not there yet, "already …" and "nothing …" for no-op
  results. A machine helper's usage error prints `error: …` and
  `  vmchamp-forward --help` instead of the whole help; forwards list as
  `http://NAME.localhost:8080 · port 8080`. Machines are replaced once
  at their next start (the helpers live in the image).
- `vmchamp-copy` with an empty stdin copies nothing and exits 1; it no
  longer empties the host's clipboard.
- `vmchamp mounts rm` of a dir that is not mounted (or in a project
  without settings) says `nothing removed` and exits 0.
- `vmchamp self status`: a leftover ssh entry is called `ssh entry`, and
  `vmchamp rm --all`'s hint says what it really removes (every project
  without a machine).

- `vmchamp --help` no longer explains `-m`: it is no global option
  (`vmchamp -m x status` is an error), and each command that takes it
  lists it in its own help.

- The Christmas tree in the greeting (the Advent Sundays) has a star and baubles.

- `vmchamp fork` leaves the settings `mounts` and `devices` out: they are
  this host's paths and USB devices, and a mount dir missing on the
  target made start fail there. The question and the line after the fork
  say so; set them up on the target again.
- `--help` of setup, mounts (and add, open, close), move and fork is back to
  two lines of description; the details are in guide/. The guide and both
  skills follow today's changes: the custom setup (logs `--custom`, rm,
  move and fork take it along), the feature nix, `vmchamp-notify --popup`,
  `-m` for scratch machines, the config key `mounts`, what setup applies at
  once and what start asks.
- **An emptied file says it got the default back**: when you empty the
  custom setup (`vmchamp setup`), the config (`vmchamp self config edit`)
  or one of your features (`vmchamp features edit`) in the editor, the
  editor opens again with the template, a comment at the top says it is
  the default again, and the terminal says so in a line. Closing it
  without a change saves the template. Before, the config stayed empty
  and an emptied feature was an error.
- The filter view's header shows the project's name plain bold, no more
  colour gradient (it looked restless).
- **`vmchamp setup`'s USB devices page** is calmer: yes or no stands at
  the left of each device (yes bold, no dim), in a column of fixed
  width, so the list no longer shifts while you switch one; the details
  line up (`vendor:product`, kind, serial as `s/n`). The "not yours on
  this host" note is gone from the list: setup still asks on saving.

- **The network mode changes only in `vmchamp setup`**: `vmchamp network`
  is gone, with `network --for`. `vmchamp setup network=MODE` (or the
  form's row) saves it, and a running machine switches at once where it
  can, as before. New: `internet (until stop)` and `all (until stop)` in
  the form, `vmchamp setup network=internet-until-stop` or
  `all-until-stop`, switch a running machine only until it stops; the
  setting stays, so the next start has it again. `vmchamp status` shows
  `network internet (until stop, then filtered)`, `vmchamp unattended
  status` the field `network_until_stop` (`network_timed` is gone); in
  the machine the prompt shows `(internet until stop)` and `vmchamp-info`
  the mode after. The form offers only the modes that change something,
  and none until stop for a machine in `closed`. Machines are replaced
  once.
- **`vmchamp filter` is for the rules only**: the filter view shows the
  network mode at the top but no longer switches it (key `m` is gone);
  outside `filtered` it says the rules apply only there (`vmchamp setup
  network=filtered`).
- **`vmchamp filter add --for` (timed rules) is gone**, with `filter rm
  tN`, the timed section of `vmchamp filter` and the filter view, and the
  `timed` field of `vmchamp unattended filter`.
- **`apt search` and `apt install` work at once** in a new Debian or
  Ubuntu machine: apt's package lists stay in the base (about 20 MB on
  Debian) instead of being removed; bases are built anew every 7 days, so
  they are fresh enough. Machines are replaced once.
- **Shorter question when a machine has updates**: "app has updates
  (features or base). Rebuild it? /work and /home/you stay, everything
  else is rebuilt (Docker data too)"; the same ending for setup's and
  the engine move's recreate questions and the newer base offer.
- **zsh completion without an fpath dir of yours**: `vmchamp completion
  --install` now adds just one marked line to `~/.zshrc`, which sources
  `~/.local/share/vmchamp/completion.zsh`; before it added a block of lines.
  `--uninstall` removes both. A block from an earlier `--install` is not
  found any more: remove it by hand.
- **`vmchamp logs --builder`** shows the builder's network helper log too,
  **`--bootstrap`** the bootstrap's; `--builder-net` and `--bootstrap-net`
  are gone.
- **The machine goes with `-m NAME|DIR`** (`--machine`): every command that
  works on a machine (start, scratch, stop, pull, rm, move, status, logs,
  setup, features add/rm, filter, fork and the unattended
  ones) takes it only so, anywhere among the options; without it, the
  current directory's project. `rm` takes `-m` more than once. Other words
  never name the machine: `vmchamp start app` is refused with
  `app: the machine goes with -m: vmchamp start -m app`. So a machine may
  be named like a subcommand or network mode, and `setup` takes a directory
  with `=`. Tab completes machine names (with their state) and directories
  after `-m` in bash, zsh and fish.
- `vmchamp rm` asks in one line: `Remove app (running: sessions end, home
  too)?`, `Remove scratch tmp-k3x9 (stopped, nothing stays)?`, another
  directory's project with its directory (`~` for your home); without a
  kept home it says `only /work stays`. `rm --all` and `--leftovers` ask
  `Remove these 3 (homes too)?`. Afterwards it says what it freed:
  `removed scratch-5826 (1.4 GiB), home (12.0 MiB), unused vm base disk
  (536 MiB)`.
- **The `vmchamp setup` form**: a grey note beside each value says what it
  means (`medium` · 4 CPUs, 8 GiB, `closed` · no network at all) and
  follows ←→; the details are in `guide/setup.md`. Below the settings are
  buttons, `[ Save and start ]` `[ Save ]` without a machine or with a stopped one,
  `[ Save and restart ]` `[ Save ]` where new sizes need a restart, else
  `[ Save ]`: ↓ (or Tab) reaches them, ←→ choose, Enter presses; no
  question follows the save any more. Enter on a setting goes to the next
  one, on advanced or features it opens them. Only the name is typed (the
  key line says "type a value", highlighted); every other setting changes
  with ←→ and space only, values off the steps (`cpus=6`) and the whole
  features list are `vmchamp setup KEY=VALUE`. The line below the buttons
  stays blank unless it says why a setting is locked, what was wrong with
  the typed name, or, while typing it, what it takes; the form never
  jumps. The chosen row always shows both arrows, the one at an end dim. Esc cancels the form
  ("cancelled, nothing saved", exit code 130 as Ctrl+C); after the save
  setup names the saved file. The first `vmchamp start` or `scratch`
  without settings shows the form with `[ Save and start ]` `[ Save ]`;
  Save ends there without starting (exit code 0). The notes' column stays
  put while values change. `features …` and `advanced …` (the … marks a
  list of their own) open with Enter only; the key line says "space
  toggles" on a yes/no. In the features list ←→ switch a feature. ←→
  on a locked feature shows why it is locked. A narrow terminal
  gets a short key line. A too small disk names the range (10 to 2048 GiB),
  and an unknown `setup KEY=VALUE` lists the keys in lines.
- Built with Go 1.27.5: its security fixes for the `net/http` client
  behind an https proxy (`self upgrade`) and for `encoding/json` reach
  vmchamp.
- **The release ships the Go modules' licence texts**: `THIRD-PARTY-GO.txt`
  (next to the binary, in `SHA256SUMS` and in the sources tarball) has the
  licence texts and NOTICE files of the Go standard library and of every
  Go module linked into vmchamp; THIRD-PARTY.md lists these modules with
  version and licence, where the MPL-2.0 source of filepath-securejoin is,
  and the embedded Podman seccomp profile (Apache-2.0).
- Container machines block the kernel crypto socket `AF_ALG`, as Docker
  does: on a host kernel without the fix for CVE-2026-31431 ("Copy
  Fail") it lets anything in the machine write the page cache of files it
  can read. Container machines are rebuilt once at their next start (asked);
  /work and the home stay.
- `vmchamp-forward --help` in a machine names the service of each kept
  port (`5432  PostgreSQL`, `11434 Ollama`, …), in two columns. New
  machines get it; existing ones keep the bare list until rebuilt.
- The skills (`vmchamp skill`, and in new machines `vmchamp-machine`)
  point to the filter view first when a rule is needed: `vmchamp filter`,
  select what was blocked, Enter allows it; the exact rule follows.
- The skills checked against this week's commands: `vmchamp skill` lists
  the setup key `notify`, `vmchamp-notify`, `self upgrade` (`--check`
  only reads; packaged installs update through apt, dnf or the AUR),
  `self uninstall` and `self repair` as the user's, the filters of
  `unattended blocked` and `made_by_newer`; `vmchamp-machine` (new and
  rebuilt machines) names `AF_ALG` among a container machine's limits,
  what a reboot inside does, and `@docker-ce` for Docker's packages.
- vim in machines writes no swap files and keeps the undo history across
  sessions in the home (`~/.vim/undo`); the backup while writing goes to
  `~/.vim/backup`, not next to the files in /work. vmchamp's vim settings
  (these, vim's `defaults.vim`, no mouse) are a system file now
  (`/etc/vim/vimrc.local` on Debian and Ubuntu, `/etc/vimrc.local` on
  Fedora and AlmaLinux 9 and 10, a vim plugin on AlmaLinux 8, beside
  `archlinux.vim` on Arch and CachyOS) instead of a `~/.vimrc` for new
  homes; a `~/.vimrc` can still change each. New and rebuilt machines
  get it.
- `vmchamp self upgrade` on Arch names the right update: for the AUR
  package vmchamp-bin your AUR helper (`yay -Syu`, `paru -Syu`) or
  `makepkg -si`, for a repository package
  `sudo pacman -Syu` (it said "update it with pacman").

### Fixed

- ssh entries of another setup (`VMCHAMP_DIR`, another
  `XDG_CONFIG_HOME`): `self repair` and every start no longer add the
  default setup's `Include ~/.ssh/vmchamp/*.conf` line to
  `~/.ssh/config` when only that setup's line is there, so `self
  uninstall` of such a setup leaves `~/.ssh/config` as it found it.

- `start --desktop` on a Fedora vm machine: the viewer stayed black.
  SELinux kept the machine's ssh from reaching the desktop; the desktop
  now runs in the user's own SELinux domain, as the user's other
  programs do.

- Feature podman on Ubuntu 22.04 (Podman 3): podman commands in the
  machine no longer print warnings about `default_subnet_pools`, which
  Podman 3 does not know. There only Podman's default network gets the
  free range; networks made with `podman network create` take Podman's
  own addresses as before.

- Release tooling: the repo signing commands printed for the
  maintainer's machine name each file, copy only those into a fresh temp
  folder, check their checksums before signing and pass them to gpg after
  `--`; repo.sh stops if anything else shows up in its signing folders.
  The shared-folder variant is gone.

- Release tooling: the release signature command printed for the
  maintainer's machine no longer signs SHA256SUMS in the folder the
  workvm shares; it copies that one file by name into a fresh temp
  folder, checks it is a plain file with the checksum release.sh built
  (`shasum -a 256` where `sha256sum` is missing, as on macOS), signs it
  there and copies only the signature back. The shared-folder variant is
  gone here too.

- `start --desktop`: the machine's socket path is taken only as a plain
  path ending in `vmchamp-desktop.sock`, so nothing in it can make ssh
  fill in values from the host.

- `start --desktop`: without `XDG_RUNTIME_DIR` the host's socket folder
  is in `/run/user/UID` when there, and every folder of the temp-dir
  fallback must be the user's own and private (no links); the viewer's
  log and socket are checked too.

- The desktop viewer no longer lets the machine set the host's selection
  (PRIMARY), honours `clipboard=no` for the clipboard as `vmchamp-copy`
  does, and never shows a password dialog for the machine.

- The desktop in the machine takes only the machine user's programs
  (an X cookie, plus `xhost` for the user's own uid); other users in the
  machine are refused.

- `vmchamp-info filter ask`: a machine can now only ask for
  `name/https` or `name/http` rules on one port; `ip/` rules, ranges,
  `@allports`, `*.` a public suffix or shared hosting domain, and
  wildcard-DNS services are refused (add such a rule yourself on the
  host).

- A denied ask stays denied for an hour however the machine writes the
  rule (a trailing dot, leading zeros, a one-port range, a port group).

- The ask dialog in `vmchamp filter` spells out the groups and ports a
  rule opens, and checks the rule again before allowing it.

- `vmchamp filter`: in the blocked pane the cursor stays on the row you
  were looking at when new blocks or asks arrive; Enter waits a moment
  if the row under it just changed, and the message names the rule.

- `vmchamp filter`: `a` on a wide group such as `@host` or `@internet` in
  a project's groups view asks before allowing it on every port.

- 🔐 **USB devices in a container machine (rootful engine) fail closed.**
  When vmchamp cannot bring the machine's USB devices up to date (the
  helper in the machine fails, is stopped or does not end), it stops the
  machine instead of leaving a device there it should not have, and says
  why in `vmchamp logs --bridge`. A failed update is tried again, also
  after the last device was taken out of the setting; a part of the
  machine's `/dev` the helper cannot look into no longer keeps it from
  removing what it found. Taking a device out of a running container
  machine now says that a device a program there has open stays usable
  until the machine stops.
- The USB access rule file is written readable (mode 0644) whatever your
  umask, so vmchamp can read it again and `vmchamp self repair` can take
  its rules back; the command printed to do it by hand does the same.
- 🔐 **~/.ssh/config: only vmchamp's own lines count as vmchamp's.** An
  `Include` of yours that merely has `vmchamp/` in its path (say
  `~/dotfiles/vmchamp/…` inside a `Host` block) was taken for vmchamp's:
  `vmchamp self repair` moved it and `self uninstall` deleted it. Now only
  `Include ~/.ssh/vmchamp/*.conf` and a setup's
  `~/.ssh/vmchamp/setup-…/*.conf` are vmchamp's. vmchamp's changes to
  `~/.ssh/config` wait for each other (two starts at once lost a line),
  start over when the file changed meanwhile, and reach the disk before
  the file is replaced (no empty config after a crash).
- 🔐 An editor `vmchamp-open` starts no longer opens a session in another
  setup's machine of the same name (with two setups of the same ID,
  `open.NAME.ID.vmchamp` reaches the one whose `Include` comes first):
  vmchamp-open then says so and starts nothing; it also refuses while
  `~/.ssh/config` does not include the machine's entry where ssh reads it.
- `vmchamp self uninstall` looks at `~/.ssh/vmchamp` again right before
  removing it: entries another setup made (and the shared key it uses)
  while the question waited stay.
- vmchamp writes a machine's ssh entry only for a plain machine name and
  user name.
- 🔐 What a machine prints is never shown as vmchamp's advice: an error
  that carries a machine's output (clone, git to the machine) no longer
  shows its last words as the indented command to run; lines about
  Docker's and Podman's networks in the machine are one plain, cut line
  each; and text from a machine in errors and warnings keeps only plain
  text colours (no hidden, reversed, blinking or background text, no
  bidi or zero-width characters).
- A start with feature docker or podman no longer hands all of the host's
  networks (LAN, VPN) to the machine on its command line: only those in
  10.123–10.127, which its Docker and Podman pools must avoid. That step
  now gives up after 2 minutes and keeps at most 16 KiB of what the
  machine says.
- `vmchamp setup`, after adding a USB access rule, no longer says a
  running machine gets the device "in a moment" when it runs without a
  USB controller yet: it says the device comes with its next start.
- A feature that does not fit a Linux says so once, in one sentence:
  `feature desktop does not go on alma10: AlmaLinux 10 has no X server …`
  (was "does not fit a container with alma10: not on a container with
  alma10: …", for a vm too).
- The filter view's key line lists Esc beside q for quitting (`q/Esc
  quit`); both lines still fit 80 columns.

- **`vmchamp self status` writes nothing**: it no longer writes the
  virtiofsd AppArmor profile to the cache. Without a current copy there,
  its hint says that the next `vmchamp start` of a vm machine writes it
  and shows the sudo line (with `virtiofsd_sandbox=confine`: unset it
  first). `status --verbose` of a container in network mode `filtered`
  (or `internet`, `all`) whose netd has no runtime dir yet no longer says
  "no netd". Over TCP, netd's DNS no longer hands the machine an empty
  message for a server answer it cannot read (nothing, as over UDP); a
  start cancelled while it checked virtiofsd's sandbox no longer makes
  later checks in that run fail.
- Feature podman on Fedora installs `crun`: Fedora's podman runs crun,
  but its packages may bring only runc (a Fedora rawhide machine had no
  crun).
- Feature nix: the shell runs devbox's global init hooks (`devbox global shellenv --init-hook`), not only its PATH.

- The filter view's blocked pane no longer hides blocks whose rule (or
  their group's) is only a suggestion left off, as all of a new rules
  file's template are: with no rules file it stayed empty while
  `vmchamp-info filter blocked` listed them. Allowing such a block turns the
  suggestion on (above the rule that denied it); an agent's ask for it
  is added as a rule of its own, with the ask's note.

- **Setups with `VMCHAMP_DIR` (or `XDG_CONFIG_HOME`) no longer touch each
  other's ssh entries.** All setups shared `~/.ssh/vmchamp`, so `vmchamp
  self repair` in one setup offered another setup's entries as leftovers
  (`--yes` removed them), `rm` and `self uninstall` could take another
  setup's entry of a project of the same name, and two such projects
  overwrote each other's entry. Now a setup other than the default keeps
  its entries in a folder of its own (`~/.ssh/vmchamp/setup-…`) with its
  own `Include` line, and repair, `rm` and uninstall look only there. The
  default setup's entries stay where they were. Such a setup writes its
  entries anew in its folder at the next start; its old ones in
  `~/.ssh/vmchamp` are then offered as leftovers by the default setup's
  `vmchamp self repair`.
- Bash completion for `vmchamp-desktop` (feature desktop) and for `vmchamp-info filter ask` in the machine (MachineRev 26).
- The help banner's name stands beside the cup's lower three lines, flush
  with its foot (it was flush with the rim, the foot alone below).
- With `NO_COLOR` the filter view shows the cursor row again (reverse
  video, bold and faint stay; only colours go, as NO_COLOR asks).
- The groups editor (`vmchamp filter groups`) no longer crashes when
  `d` deletes the last entry of a group twice in a row.

- Warnings from inside the machine stay on the screen as warning lines
  (also without a terminal) instead of flashing past in the spinner or
  being dropped: a timezone or locale the base lacks (it keeps UTC /
  C.UTF-8), the user's systemd without the pids controller (rootless
  Podman), unpinned repositories in network mode filtered, and a home
  that could not be seeded or get the machine skill's links. Machines
  are replaced once (MachineRev 24).
- `rm --leftovers` and `rm --all` named `rm --force` for a kept repo,
  which removes the current project instead: they now name
  `rm --leftovers --force` / `rm --all --force`. A no to its question
  says "nothing removed", not "removed 0 leftovers".
- fork: a no to installing vmchamp on the target ends with "nothing
  forked" like a no to its own question; an ssh failure says so instead
  of telling you to install vmchamp there.

- **The filter view keeps the cursor in sight**: in a long list (rules,
  blocked, groups) the row at the cursor no longer hides at the bottom;
  the keys wrap on a narrow terminal (q quit and L layout were cut off
  at 80 columns); a row too long for its box
  ends in "…"; a window too small for the boxes says so instead of
  breaking them.
- `vmchamp status` lists the USB devices one per line, the state after
  a " · " (it was one long line, "ANT Stick (attached) · Ledger Nano
  (not attached: … (…))").
- The filter view's header shows the network mode in force: after
  `vmchamp setup network=all-until-stop` it said the setting's mode,
  now "all (until stop, then internet)", as `vmchamp status` does.
- **`vmchamp setup` redraws when the window changes size**, at once and
  without leftovers, and its keys line says "Enter opens" on custom
  setup (it said "Enter next" and opened the editor).
- **Reports fit narrow terminals**: in a table the widest middle column
  is cut first, so the last keeps its room (`vmchamp features` showed
  only "…" for the summary at 80 columns); long settings in `self
  config`, problems and their fixes and the `self status` header go on
  indented on the next line, broken between words, not mid-word under
  the keys. Piped output is unchanged.
- **Docker's and Podman's networks in a machine no longer hide the
  host's**: the features docker and podman get a pool of
  10.123.0.0/16 … 10.127.0.0/16 free of the host's networks (a vmchamp
  machine with Docker as the host: nested, the feature vmchamp), chosen
  at each start and kept while free. Docker moves when the machine
  boots (it restarts for it; on a running machine a warning says so),
  Podman at any start. A pool of your own (daemon.json,
  containers.conf) stays. Only when all five are taken a one-line
  warning remains.

- **`vmchamp rm` of a container machine no longer waits for another
  start's base build** on the same engine (minutes on a cold cache): it
  removes the project's custom layer images without the engine's lock.
  It takes the machine's own lock instead, so it waits only for a start
  or stop of that same machine.

- **Rootless podman in a container machine no longer fails now and then
  with "controller pids is not available"**: the podman feature turns on
  linger for the user, so their systemd starts at boot and stays (also
  podman.socket, and containers that outlive a login), and every start
  checks that it passes the pids controller on to podman's containers,
  restarting it once if not.

- **`vmchamp mounts open` errors say only why**: sshfs's warning about
  transform_symlinks, printed at every mount, no longer comes first.

- Security: an extra mount (`vmchamp mounts add`) can no longer be
  re-pointed by a machine that writes a dir on its way: its real path is
  recorded when it is added (or at its first start), and start refuses it
  when a symlink now leads elsewhere (`vmchamp mounts rm DIR`, then `mounts
  add DIR` takes the new place). `mounts add` warns and asks when a
  machine writes on the way (its project dir, a rw mount, the machines'
  homes).
- Security: `vmchamp mounts add` also warns of `~/.aws`, `~/.azure`,
  `~/.kube`, `~/.docker`, `~/.password-store`, `~/.mozilla`,
  `~/.local/share/keyrings`, `~/.config/gh` and `~/.config/gcloud`.
- Security: `vmchamp mounts open` keeps the machine's symlinks from naming
  host files with sshfs's `contain_symlinks` (a warning where sshfs lacks
  it), passes sshfs an absolute machine path, refuses a host dir in the
  machine's home on the host or in its mounts (a loop), and warns that git
  there runs the machine's repo config.
- **`apt install <Tab>` completes package names** on Debian and Ubuntu
  machines: the base keeps apt's package cache, which the Debian and
  Ubuntu images turned off (their `docker-clean` apt config is gone).
  About 90 MB more per base.
- **A vm's failed feature install no longer prints the whole install
  script**: the error says how it exited, with the last lines of output.
- **A second `-m`** to a command that takes one machine is an error
  (`-m given twice: start takes one machine`); the last one used to win
  silently.
- A new git hook or config a running machine writes is no longer taken
  as told when the bridge's notice did not reach you (over the rate
  limit): the next start or stop warns of it.
- Security: a git warning written only to your ssh login terminal (OSC
  777, which many terminals drop without a word) no longer counts as
  told: start and stop still print it.
- Security: a container machine can no longer pose as your ssh login on
  the host: notices and popups take the terminal and X display only of a
  login in the host's own namespaces, a display from a login only on this
  host (`:N`, `localhost:N`), and its Xauthority file only if it is a
  plain file of yours.
- Security: the `.git` check warns of more config that makes git on the
  host run a program or go elsewhere: `interactive.diffFilter`, diff and
  merge tools, `submodule.*.update = !…`, trailer, sendemail, browser,
  man, guitool and tar commands, `http.proxy`, and the remotes' URLs.
  It reads `.git/config` itself (no link, no fifo, at most 1 MiB) and
  gives it to git, which can no longer hang on it.
- Security: `clone` and `pull` refuse a repo whose config has a remote
  named like the machine's URL (`[remote "NAME.vmchamp:/work"]`), with
  which git would fetch from and push to another host.
- Security: names and values in the `.git` warning (and other lines
  vmchamp cleans) lose bidi and other invisible format characters, so
  `pre-commit` plus U+202E no longer shows as `pre-commit.sample`.
- A popup in the filter view (the save question) no longer lies with its edge on a line of the view's frame:
  it stays centred and gets an empty line or two above its keys.
- Tab on a path (`vmchamp setup ~/…`, `move NAME ~/…`, `mounts add ~/…`)
  is left to the shell: zsh no longer inserts `\~`, and names
  with spaces are quoted in bash and fish.
- A reboot inside a machine starts it again (broken in 0.1.0-beta.1: the
  start after the reboot was refused for want of a terminal, so a vm lost
  vmchamp-copy, -open, -forward and its port forwards until the next
  `vmchamp start`, and a container stayed off). It runs `start --detach
  --no` now: a reboot never rebuilds nor replaces the machine.
- Security: tools/release.sh refuses a branch, remote, folder, ssh name
  or `DOCKER_HOST` with characters a shell reads, and quotes them in the
  commands it prints for your machine: a branch named `x$(cmd)` could
  have run `cmd` where your release keys are.
- Security: the host's git (`clone`, `pull`) no longer runs a program a
  machine planted in a project's repo while it was mounted: `status` no
  longer looks into submodules (whose own config could set a clean
  filter), `push` signs no push certificate (`push.gpgSign` with
  `gpg.program` in the repo's config) and neither `push` nor `fetch` goes
  into submodules.
- Security: `vmchamp setup network=closed` (or any mode that applies only
  at the next start) on a machine in `all` or `internet` until stop ends
  that switch at once: the machine goes back to its own mode until it
  stops. Before, the wider mode stayed in force, while the output named
  the machine's own mode and status pointed to this very command.
- Security: a container machine on rootful Docker or Podman can no
  longer keep a USB device node by a hard link (elsewhere in `/dev` or in
  a subdir of `/dev/bus/usb`) and so reach a device that later gets that
  bus address: each device sync removes every USB node in the machine's
  `/dev` but the picked devices' own.
- Security: on rootless Podman, `vmchamp start` asks for a new machine
  once a device the machine got is unpicked or gone, instead of binding
  that node again (by then maybe another device's).
- Security: a container machine can no longer stall the device sync for
  good (by stopping its helper): it gives up after 30 seconds, and
  `vmchamp status` says the devices were not passed.
- `vmchamp setup` of a project asks about the USB access rule only
  when it adds one for a device that project picks: the setup of any
  other project no longer asks to remove rules it never had to do with.
  Without a serial number, setup warns that the rule matches every
  device of that model.
- The udev rule file keeps every user's entries when a hand edit left a
  vmchamp mark without its rule line: the mark is dropped, no other line
  is taken for its rule.
- A suggested network rule (filter view, `unattended blocked`) is
  never a pattern (`*`, `*.com`) made from a name the machine sent.
- The ssh entry refuses a ProxyCommand with a control character (a
  newline in vmchamp's path, an `XDG_*` dir or the engine's host) instead
  of writing options of its own into `~/.ssh/vmchamp/`.
- `vmchamp fork` prints the target's notes, errors and directory without
  terminal escapes or control characters (C1 ones too, in every error
  line), and either end refuses an endless first line from the other.
- Security: the receiving end of `vmchamp fork` writes no more than the
  room it checked for (a tree that grew since the question is refused
  before it fills the disk) and refuses sparse file entries, which never
  come from fork.
- Security: the `vmchamp fork` question names the host access the machine
  gets on the target: its mounts, USB devices, ssh agent forwarding and a
  clipboard setting other than the default, and warns of `.git` entries
  host git would run that were not checked yet.
- Security: `vmchamp fork` refuses a target that has a custom setup left
  under the project's key, like its other leftover files, instead of
  taking it over.
- `vmchamp fork` no longer hangs on a file that turns into a fifo while it
  packs; it is left out like the other fifos.

### Internal

- e2e fixes from the weekly run of 2026-12-11: the filter view test
  opens `vmchamp filter` (Tab to the blocked pane, Ctrl+S saves), the
  ssh entries of a machine whose config dir a test moved, status rows
  `userns no` and `setuid off`, the self status item of a container whose
  netd is gone (labelled with the machine's name), the bridge log after
  a hung bridge, Podman 3's network check.

- e2e `TestGroupsLive` (was `TestLiveGroups`) runs in the weekly live
  run, on a filtered Debian container: every shipped forge, package and
  registry group, now with `@claude-code`, `@docker-hub`, `@ghcr` and
  `@quay`; per group a host of it is blocked with nothing allowed, and
  the tool's typical install works with only the group allowed.
  `e2e/run.sh` no longer runs it as a separate vm step after the main
  run (nightly skips it).
- Fuzz targets for the groups file (round trip), the asks file, the
  blocks record and its suggestions, `vmchamp-info filter`'s views of the
  host's answers and the host command they offer (it parses in bash as
  exactly its words), and the bridge's `net ask`. A suggested rule is
  now the rule's text as the rules read it (a name in lower case; netd
  lowercases names already, so nothing changes in use).

- internal/netd TestForward and TestForwardRemoveOpen no longer fail
  under `go test ./...` load: they check the removed forward's listener
  is closed instead of dialing its TCP port, which another test may
  take as soon as it is free.

- **A built-in VNC viewer** for the coming `start --desktop`: TigerVNC

- The vm tools bundle's QEMU is built with USB host passthrough (libusb,
  usb-host): a new recorded vmassets bundle.
- golang.org/x/net 0.64.0 (GO-2026-7051, GO-2026-7052: CPU use in IDNA
  and HTTP/2 trailers; vmchamp does not call the affected code) and
  golang.org/x/crypto 0.60.0, which it needs.
- **A built-in VNC viewer** for `start --desktop`: TigerVNC
  1.16.2's `vncviewer`, fully static (musl, FLTK 1.3, X11 + Xft; no
  TLS, RSA-AES, H.264 or translations, as it only talks to the user's
  own Unix socket), built in the release Dockerfile's stages `viewer`
  (all tarballs pinned by sha256, reproducible) and shipped as its own
  bundle `viewer-amd64.tar.xz` (a release asset, ~1.9 MB, recorded in
  `tools/viewer-static/`). vmchamp embeds it (build tag `viewer`) and
  extracts it once to the cache, checked and locked as the vm tools;
  `engine.ViewerTool()` takes `VMCHAMP_VNCVIEWER`, else the built-in
  one, else the host's `vncviewer`. `build.sh` builds without it when
  it cannot get the bundle. `vmchamp self status --verbose` shows the
  viewer; the sources tarball has TigerVNC's and FLTK's source;
  THIRD-PARTY.md credits the viewer's libraries; `tools/upkeep.sh
  --only viewer` watches TigerVNC, FLTK 1.3, x.org's libraries and the
  stage's Alpine packages.
- Compatibility with state from before v0.1.0-beta.1 is gone: base
  records keyed by an engine's socket path, a machine's missing `clone`
  label read as false, the kvm udev rule looked for in
  `/lib/udev/rules.d` (every supported guest is usr-merged; machine
  revision 23: machines are rebuilt at their next start). The refusal of
  a machine made by a newer vmchamp stays.
- tools/upkeep.sh counts days in UTC: shortly after midnight east of UTC a
  release was a day older than it is (its tests failed in that hour).
- e2e: a mount through a symlink re-pointed after it was added is refused
  at start (audit MNT-1); new TestFeatureNix (vm and docker, full mode):
  the nix layer with the pinned nixpkgs, `nix shell nixpkgs#hello`
  (audit CUS-2). The nightly's wording checks follow behaviour instead:
  the rebuild question by its `[y/N]`, a changed run_layer by unattended
  status, apt completion with ripgrep-all beside ripgrep.
- Tests keep `--help` descriptions at two lines and the skills' feature
  lists equal to the built-in features; removed commands (`vmchamp
  network`, `--for`) may not come back in a skill.
- tools/licences writes the MPL-2.0 source note in THIRD-PARTY.md too (it
  was hand-written and would go stale on a filepath-securejoin update).
- Release notes for users in RELEASE-NOTES.md (all versions, newest
  first); tools/release.sh takes its "## Unreleased" as the release's
  text on GitHub, with a link to CHANGELOG.md.

- vmchamp's own question window, `vmchamp internal popup` (the bridge
  runs it for `vmchamp-notify --popup`): a machine's text with up to 4
  buttons in an X11 window, and if asked a text field, also a hidden one
  (dots; the typed glyphs never go to the display); nothing asks for
  one yet. The field selects with
  Shift and the keys, the mouse (drag, double click) and Ctrl+A; Ctrl+C,
  X and V use the clipboard (a hidden field gives nothing to it). Over
  the field the pointer is the text cursor of the cursor theme (found
  as libXcursor does, in Go), else an own I-beam in the colours of the
  cursor shown at the start. Untrusted forwarding (`ssh -X`) hides
  RENDER, and the popup says to use `-Y`. Pure Go (xgb, XRender, the Go
  fonts embedded), no C libraries: the glyphs go to the display once, so
  a hover or a key costs a few hundred bytes, not a picture of the
  window. Request as JSON on stdin,
  answer as JSON on stdout; the frame ("Question from machine NAME", the
  title) is the host's, the machine's text is shown as a quote, plain,
  with runes the font lacks as "?". Tests on an X display
  (`VMCHAMP_POPUP_TEST_DISPLAY`, such as an Xvfb) with byte budgets.
- `tools/upkeep.sh --only nix` (also in a full run) checks the feature
  nix's pinned Nix: both sums against the release's `.sha256` files and
  its install script, and a newer Nix (the one nixos.org's installer
  installs) is NEW once 7 days old.
- Fuzz tests of what the machine or the outside sends: the bridge's
  requests, notices and copies, the terminal filter for a machine's
  output, settings and config files, feature files, fork streams, the
  release's signature, `SHA256SUMS` and version, the ssh entry, layer
  build output, man pages.

- The GitHub Pages site is only the apt and dnf repos (deb/, rpm/,
  `vmchamp.asc`): no index.html, vmchamp.sources or vmchamp.repo; the
  install test runs the README's steps, a test compares them (comment
  and blank lines outside the here-document aside).
- An AUR install test (`TestAurInstall`): the PKGBUILD aur.sh writes,
  built with makepkg and installed by pacman in the release's Arch
  image, namcap checked, upgraded to a newer release.
- `tools/release.sh` prints every step with a key or login for the
  maintainer's own machine: minisign, `git push`, `gh release create`
  (the files fetched with `scp -r` from the workvm) and the AUR push (its
  two files by `scp`); no key, token or GitHub login on the workvm. With
  the setting clone it names `vmchamp pull` and the tag to set.

- The virtiofsd probe, cut short (Ctrl+C), reports the cancel instead of
  what virtiofsd said meanwhile, and kills its whole session; this made
  TestProbeVirtiofsdCancelled flaky under load (5 of 300 before, 0 after).
- **AUR package** vmchamp-bin, replacing the old one (pkgver 0.1.0beta.2
  for 0.1.0-beta.2): each release writes its PKGBUILD and .SRCINFO
  (`build/release/vX/aur/`) and prints the commands to push them.
  vmchamp-git is dropped: the AUR has vmchamp-bin only.
- The e2e hardening test checks setuid with `stat`, so it passes on SELinux
  hosts too (`ls -l` adds a `.` there); checked on Podman 6.2 on Fedora 45.
- **Releases are built by one multi-stage Dockerfile**,
  `tools/release/Dockerfile`, with the tag as the context (`git archive`):
  the vmassets bundle (the recorded one; built only for a new record:
  the qemu-static stages live there now, `tools/qemu-static/build.sh`
  builds its target `qemu-static`), the sources tarball, the binary, the
  .deb and .rpm (nfpm pinned by sha256 in the Dockerfile), SHA256SUMS
  and the AUR files (`tools/aur.sh` in an archlinux stage, the sums from
  the same build); every step without a download runs without network,
  every download is checked (ADD --checksum, signed apt and apk, git
  commits, Cargo.lock, go.sum, QEMU's signature). The workvm needs only
  git, docker with buildx and curl: no nfpm, createrepo-c, rpm or
  apt-utils there, no minisign anywhere. `tools/release.sh` prints the
  minisign commands for your own machine (in the project folder, or over
  ssh through `VMCHAMP_RELEASE_VIA`), waits for `SHA256SUMS.minisig2` and
  checks it with vmchamp's own code (`tools/minisig`, internal/upgrade);
  a bad one is moved aside. The apt and dnf repos (`tools/repo.sh
  --fetch`, then `--sign`) are built in a container without network,
  removed on every exit; the repo key signs them on your own machine
  too (below). Tests sign with Go (`internal/minisign`). New flags:
  `--sig-wait`, `--no-repo`, `--test`; gone: `--install-tools`,
  `--key-wait`, `--sources-only`.
  Two builds of one tag give the same SHA256SUMS. QEMU's configure runs
  without network (`--disable-download`; wheel and pip from Alpine, so
  nothing comes from PyPI any more); a built bundle that differs from the
  record shows the VERSIONS diff and how to record a new one.
- **The apt and dnf repos are published by GitHub Actions**, no
  gh-pages branch: `tools/repo.sh --pack vX` packs the signed site
  reproducibly as the release asset `vmchamp-repo-vX.tar.gz` (in the
  printed `gh release create`), and `.github/workflows/pages.yml` deploys
  it to GitHub Pages when the release is published (or by hand for a
  tag). Before that `tools/pages-check.sh`, from the tag's checkout,
  vouches for every file: the packages against their releases'
  SHA256SUMS (the release key, vmchamp's own `minisig`), the signed rpms
  by the repo key and byte for byte the release's apart from the
  signature header, InRelease and repomd.xml.asc by the committed repo
  key and the metadata through them, `vmchamp.asc` the
  committed key; links, devices, unsafe names and any file without a rule fail it. The
  workflow's actions are pinned by commit, its token reads only.
- **The repo key signs on your own machine** (audit REL-1): no key,
  password or other secret is on the workvm any more, not even in a
  container. `tools/repo.sh --sign` (in the signing container: no
  network, no terminal needed) prints two command lines for your
  machine, like minisign's (scp from and to the workvm through
  `VMCHAMP_RELEASE_VIA`, gpg in `~/.vmchamp-repo-gnupg`; for the project
  folder too when the host shares it, for minisign as well): first the
  rpm headers (rpmsign takes their signatures through repo.sh as its
  gpg), then InRelease and repomd.xml.asc, which depend on the signed
  rpms. It waits for each round (`--sig-wait`), checks every signature
  with `tools/repo-key.pub.asc` alone (gpgv: that key, SHA-256 or
  stronger, InRelease's text exactly Release), moves a bad one aside and
  waits on. apt gets only InRelease (no Release.gpg). The repos no
  longer need a terminal (no `--no-repo` for that); your machine needs
  only gpg and ssh/scp. A test fails if the secret key is used on the
  workvm's side.
- `tools/upkeep.sh --only release` (also in a full run) watches the
  release Dockerfile's pins: Go, nfpm, the Debian and Arch images, the
  `# syntax=` line; a newer one is NEW once 7 days old.

## v0.1.0-beta.1 — 2026-12-08

### New

- **`vmchamp logs --console` on container machines**: the container's
  output (what `docker logs` shows) through the engine's API, Docker's or
  Podman's; in the overview, whole, with `-f` and `--raw`. It shows
  systemd's boot status (`[  OK  ] Started …`, failed units): a container
  now has a tty as its console. Containers of an earlier vmchamp are made
  anew at the next start (after asking).
- **Guide page of the environment variables** (guide/environment.md).
- **`vmchamp start -d/--detach`** and **`vmchamp scratch -d/--detach`**
  start the machine (building it if needed) and print the ready line, with
  no ssh session; for scripts and agents. **`-y/--yes`** on start and
  scratch answers yes to each question (replace an outdated machine,
  rebuild an old or newer base).
- **`vmchamp setup KEY=VALUE...`** sets settings without the form, also
  without a terminal (`vmchamp setup cpus=4 memory=8G
  features=docker,mise`): checked as the form checks them, applied as its
  save is. `setup network=MODE` switches a running machine at once, as
  `vmchamp network MODE` does. The shell completion offers `KEY=`, then
  the key's values.
- **`vmchamp move NAME NEWDIR`** moves a project's directory on this host
  and what vmchamp keeps of it by its path (settings, network rules, the
  home, logs), so a moved project keeps its home and name. A stopped
  machine is made anew at the next start (after asking), a running one is
  refused. start never takes a project over on its own (no guessing from
  directory names).
- **`vmchamp move --relink [NAME]`**: after a plain `mv`, run in the new
  directory, it takes over a project whose directory is gone: settings,
  network rules, home, logs and name, as `vmchamp move` does. Without
  NAME it lists those projects (name, backend, last start, old path) to
  pick one; NAME also works without a terminal. `vmchamp move` without
  arguments and `vmchamp self status` name it when projects lost their
  directory; `move --relink <Tab>` completes their names.
- **`vmchamp completion --install [shell]`** sets up the shell completion
  for your shell (`$SHELL`) or the one given: a small loader that runs
  `vmchamp completion <shell>` of the vmchamp in PATH, so an upgrade needs
  nothing. bash: a bash-completion file, fish: its completions dir, zsh:
  `_vmchamp` in a dir of its fpath that is yours, else a marked block in
  `.zshrc` (before a top-level `exec`/`return`; a linked `.zshrc` is left,
  with the lines to add). It never replaces a file of yours; again changes
  nothing. `--uninstall` and `vmchamp self uninstall` remove it, the rest
  of `.zshrc` as it was.
- **Slow package mirrors show**: a base's build and the builder's bootstrap
  warn once when packages come at under 200 KB/s for 20 seconds or more,
  naming the mirror (`warning: deb.debian.org gives 80 KB/s; the build may
  take long`); with apt the progress line shows the rate.
- **`vmchamp logs --bootstrap`** shows the console log of the vm builder's
  last bootstrap, which now stays after a failed one; the overview lists it
  on the backend vm, and a failed bootstrap names the command.
  `--bootstrap-net` shows the bootstrap's network helper log, now kept
  beside it too, and `--builder` and
  `--builder-net` the builder VM's serial console and network helper; a
  builder that does not boot names `vmchamp logs --builder`.
- **Switch the network mode in the filter view**: `m` opens a picker of the
  modes the machine's backend allows; it switches the running machine
  through the same code as `vmchamp network` (`all` asks first) without
  leaving the view: the result shows in a popup, the frame takes the new
  mode's colour at once. Only with no unsaved changes.
- **Light terminals**: `vmchamp self config` has a `theme` (dark/light);
  the network mode colours, the prompt, the filter view and the login
  greeting use darker colours on light terminals. The machine never asks
  the terminal: the theme comes from the settings, `VMCHAMP_THEME`, or what
  `vmchamp start` saw on the host.
- **The login greeting in vmchamp's look**: vmchamp's cup with a 1 instead
  of the distro's logo, the title and its line from orange to gold (the
  colours of the cat in the logo), and three short facts: OS, memory,
  disk, their keys from gold to orange. The same on every distro. Your own
  fastfetch config always wins.
- **`vmchamp setup` has an advanced section**; it stops at the ends
  instead of wrapping around.
- **`vmchamp setup` says what each size gives**: the size row's help
  lists every size with its CPUs and memory on this host.
- **`vmchamp features add` and `rm`** change a project's features without
  setup: `vmchamp features add docker`, `vmchamp features rm myapp podman`
  (a machine or directory first). They refuse what setup refuses (an
  unknown feature, one that does not fit the backend or Linux, podman
  beside docker on alma8); one there already, or not there, is only said.
  The next start applies them. Completion offers add the features the
  project has not yet and that fit, rm its own.

### Changed

- **The help banner's cup** holds a 1 and runs orange to gold, the same cup as the machine's greeting.
- **ssh aliases end in `.vmchamp`**: `ssh NAME.vmchamp` (was `ssh NAME`),
  root's is `ssh root.NAME.vmchamp` (was `NAME.root`), the editors'
  `open.NAME.vmchamp`, so a project never takes the name of a real host
  in your ssh config or network. The old aliases are gone; the next
  `vmchamp start` rewrites the entry and points a cloned project's git
  remote `vmchamp` at `NAME.vmchamp:/work`. The hostname in the machine
  stays NAME.
- **Deleting your own feature is `vmchamp features delete NAME`** (was
  `features rm`, which now takes features out of a project).
- **No terminal, no silent defaults**: what a command does never depends
  on whether there is a terminal any more, only how it looks. Where a
  command would ask and there is none, it fails with an error that names
  the flag answering it (`rm would ask: … · no terminal to answer: pass
  --yes`), instead of picking an answer: plain `vmchamp start` and
  `scratch` need `--detach` (they used to skip the session); start's
  questions (an outdated stopped machine, a refused resize, an old or
  newer base) need `--yes` (they used to keep the
  machine and hint); `rm` of a home alone needs `--yes` (it kept the home
  and removed the rest); `rm --all` and `rm --leftovers` take `--yes`
  and fail without it where they would ask (they kept those);
  `self repair` fails without `--yes` where it would ask (it kept
  them); `filter blocked --clear` gets `--yes` and fails without it (it
  cleared without asking); `setup` and a first start without settings
  say `setup needs a terminal, or settings: vmchamp setup KEY=VALUE…`.
  `-y` is short for `--yes` everywhere (`self repair`, `self uninstall`,
  `filter` too).
- **Settings files are TOML**: a project's settings are
  `~/.config/vmchamp/projects/NAME-xxxxxxxx.toml` with real types
  (`cpus = 4`, `nested = false`, `features = ["docker", "mise"]`), what
  vmchamp records itself (`engine`, `engine_host`, `clone_id`) at the end
  under `# managed by vmchamp`; vmchamp's own config is
  `~/.config/vmchamp/config.toml`. Errors name the file, the line and the
  key. Old `.conf` files and `~/.config/vmchamp/config` are not read: run
  `vmchamp setup` again (and `vmchamp self config KEY=VALUE` for your
  config).
- **`vmchamp self config KEY=VALUE...`** replaces `self config KEY VALUE`
  and sets several keys at once (none if one value is bad); `KEY` alone
  still prints one. The completion offers `KEY=` and the values.
- **The long help pages moved to the guide on GitHub**: `vmchamp help
  TOPIC` and its pager pages are gone. The reference (feature TOML keys,
  filter rule syntax, network modes, settings, JSON fields, file paths)
  is now in [guide/](https://github.com/wubbl0rz/VmChamp/tree/master/guide),
  one page per command, each starting with its `--help`. `vmchamp help X
  [Y]` now prints the same as `vmchamp X [Y] --help`; `vmchamp --help`
  links the guide. Every `--help` is shorter and uses one style: imperative
  descriptions, one-line options, UPPERCASE placeholders, 1–3 examples,
  at most 20 lines. `filter add --help` shows the rule syntax. New feature
  files link guide/features.md.
- **`vmchamp apparmor-profile` is gone**: where AppArmor blocks virtiofsd
  (Ubuntu 23.10 and later), `vmchamp start` and `vmchamp self status`
  write the profile to vmchamp's cache and show the `sudo cp …` line that
  installs it.
- **`vmchamp setup` always shows the engine of a container machine**: an
  `engine` row lists the engines that answer on the host (Docker, rootless
  Podman, the one `DOCKER_HOST` names), the recorded one chosen; engines
  that take no container machine (rootful Podman, rootless Docker) are
  named with why. Picking another one moves the machine: setup asks, then
  removes the machine on the old engine and starts it anew on the new one;
  `/work`, the home and the settings stay. No `vmchamp rm` needed any more.
- **The backend `docker` is now called `container`**: the backend says
  whether the machine is a VM or a container; the `engine` setting says
  which engine runs the container, `docker` or `podman`. A settings file
  with `backend = docker` is refused; run `vmchamp setup` again or change
  it to `backend = container`.
- **`internet` is the default network mode** on every backend; the modes
  are listed in one order everywhere.
- **Filter groups are global only**: a group block in a project's rules
  file is an error; groups live in the global groups file
  (`vmchamp filter groups`). `filter groups --global` is gone.
- **The filter view looks like the rest of vmchamp**: no own palette (your
  terminal's red and yellow, faint, reverse selection), words instead of
  symbols (`shadowed by 3`, `invalid`, `hides`), the project name in
  vmchamp's colours (orange to gold, from the cat in the logo). Every
  question in it (save, conflict, the mode picker) is a popup over the
  view instead of a screen of its own.
- **`vmchamp --help`'s banner** uses the logo's exact colours (darker on
  light terminals); the tagline is the new project description.
- **The podman feature** no longer installs podman-docker: docker and
  podman go together in one machine.
- Help texts, setup texts, the AlmaLinux greeting and the `ls` / `network`
  output were reworded in places.
- **The skill in every machine is `vmchamp-machine`** (was `vmchamp`, the
  host skill's name too, which an agent in a machine with the feature
  vmchamp could not tell apart): at
  `/usr/share/vmchamp/skills/vmchamp-machine`, linked from
  `~/.agents/skills/vmchamp-machine` and `~/.claude/skills/vmchamp-machine`.
  Each skill says which side it is for and names the other. Both are up to
  date: `start --detach`, never `--yes` unless you said so, `ssh
  NAME.vmchamp`, `setup KEY=VALUE`, `features add`/`rm`, the TOML settings,
  `self config KEY=VALUE`, `logs --console`, `scratch`, `pull`, the
  experimental `move` and `fork`. In the machine, `vmchamp-info`, its help,
  the feature install's errors and the skill name `vmchamp features add
  NAME` for features, `vmchamp network MODE` for the mode, and
  `vmchamp setup KEY=VALUE` for sudo, nested and clipboard, where they said
  `vmchamp setup`.
- **`vmchamp-info` has `kind` and `engine` instead of `backend`**: `kind`
  is `vm` or `container`, as in the settings; `engine` is `docker` or
  `podman` for a container (left out for a VM). The text output says
  `podman container` or `vm` in its first line.

### Fixed

- **Options after the machine name** (`vmchamp logs app --follow`): every
  command takes them now, and zsh and fish complete them there
  (`vmchamp logs app -<Tab>` offered nothing in zsh).
- **Ctrl+C while a VM boots ends at once** (it waited 10 s for the
  half-booted VM to power off while the timer kept counting). A first
  start cancelled this way leaves no half-made machine; the next start
  makes it anew.
- **docker and podman on AlmaLinux 8 failed in the build**: EL 8's podman
  needs EL 8's runc, which Docker's containerd.io replaces and refuses beside
  it, so dnf cannot install both. start now refuses the pair on alma8 before
  any build (`feature podman does not go with docker on alma8: …`); setup
  locks either while the other is on there and drops podman when the Linux
  changes to alma8 with both on. Each alone, and both on alma9 and alma10,
  work as before. A feature's `requires` `unfit` may name `features` for
  such a clash.
- **Docker in AlmaLinux 10 VMs did not start**: EL 10.3's kernel has
  `xt_addrtype`, which Docker's iptables rules need, only in
  kernel-modules-extra. Where the kernel lacks it, the feature docker now
  sets Docker's nftables firewall backend in `/etc/docker/daemon.json`
  (merged into one that is there; a `firewall-backend` of yours stays) and
  turns IPv4 forwarding on with `/etc/sysctl.d/90-vmchamp-docker.conf`.
  Other distros keep Docker's default. A feature's service that failed to
  start is tried once more after the features' scripts ran.
- **Containers stopped slowly (~90 s)**: the network helper ignored
  SIGTERM; now they stop at once.
- **`vmchamp logs --console`** picks the machine's own backend (it used the
  default backend before).
- **`vmchamp setup` recognises rootless Podman.**
- **`self status --verbose`** shows the note that the engine runs outside
  this container again.
- A race in the signal handling.
- **Shell completion of `vmchamp rm`** no longer offers a machine name
  that is on the command line already (bash, zsh and fish).
- **The port of a machine's ssh forward is its own**: another local
  process could bind it too (with SO_REUSEADDR) and take it over before
  vmchamp listened on it. A container's network helper that is started
  again now gets a new port; ssh picks it up by itself.
- **The VM base build no longer shows "Unable to load host key"** while
  it checks the ssh configuration: the check now has throwaway host keys
  at their places, removed in the same step. Real configuration errors
  still show and fail the build.

### Internal

- Backends describe what they can (`engine.Caps`): ~130 backend-name
  compares are gone; machine records say `kind=vm|container`, feature
  files `kind = ["vm"]`. Machine revision 9: machines are rebuilt at their
  next start (asked).
- Release in one command (`tools/release.sh`: preflight, tag suggestions,
  the asset bundle by its checksum, fetched from the release); a faster,
  smaller sources tarball; `build.sh` fetches the release's bundle.
- The old-vmchamp cleanup is gone.
- Tests: unit tests about twice as fast; the live suite checks behaviour
  (JSON, exit codes, effects) instead of wording, the wording is pinned in
  unit tests; nightly and weekly runs (`e2e/run.sh`). A machine waits for
  a slot as long as others finish, and run.sh's timeout grows with fewer
  machines at once; the check that `status` writes nothing ignores the
  cache's shared locks while other machines of the run are busy.
- README: new description and the teaser GIF.
- Argument parsing: one helper for options after the arguments
  (`filter`, `network`, `features`, `self config`, `self rebuild`), one
  subcommand table for `self` and `unattended`.

## v0.1.0-beta — 2026-12-06

- The first beta: per-project dev machines as a VM (QEMU, embedded) or a
  container (Docker, Podman), network modes all, internet, filtered and
  closed, network rules and the filter view, features, the host bridge
  (clipboard, open, forward), `vmchamp self upgrade`.
