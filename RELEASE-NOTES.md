# Release notes

What each vmchamp release brings, newest first: what you need to do,
then what you can try. Every change is in [CHANGELOG.md](CHANGELOG.md).

## Unreleased

## v0.1.0-beta.6 — 2027-01-01

### 📦 Install or update

| You have | New here | Update |
|---|---|---|
| 🐧 **Debian, Ubuntu** | [add the apt repo](https://github.com/wubbl0rz/VmChamp/blob/master/guide/install.md#debian-ubuntu-apt) | `sudo apt update && sudo apt install vmchamp` |
| 🐧 **Fedora, RHEL, AlmaLinux, Rocky Linux** | [add the dnf repo](https://github.com/wubbl0rz/VmChamp/blob/master/guide/install.md#fedora-rhel-almalinux-rocky-linux-dnf) | `sudo dnf upgrade --refresh vmchamp` |
| 🐧 **Arch Linux** | `yay -S vmchamp-bin` | `yay -S vmchamp-bin` |
| 🐧 **Any other Linux** (x86-64) | [vmchamp-linux-amd64](https://github.com/wubbl0rz/VmChamp/releases/download/v0.1.0-beta.6/vmchamp-linux-amd64), [how to install it](https://github.com/wubbl0rz/VmChamp/blob/master/guide/install.md#the-binary) | `vmchamp self upgrade` |
| 🍏 **Mac** (Apple Silicon) | [vmchamp-darwin-arm64](https://github.com/wubbl0rz/VmChamp/releases/download/v0.1.0-beta.6/vmchamp-darwin-arm64), [how to install it](https://github.com/wubbl0rz/VmChamp/blob/master/guide/install.md#macos) | `vmchamp self upgrade` |

All other files are for checking downloads, builds and licences.

### 🔒 Security and data loss: please update

**Do not run `vmchamp rm --leftovers` before you update.** In every beta
since v0.1.0-beta it could delete the home of a container machine without
asking. That happened when the project's directory was moved, renamed or
deleted, and the container engine (Docker, Podman) did not answer. The
machine's settings and network rules went too, the project's directory did not.

- vmchamp now keeps such a project and says which engine did not answer.
- `rm --leftovers` and `rm --all` ask before they delete a home whose project
  is gone. In scripts add `--yes`.
- You moved a project? `vmchamp move --relink` in its new directory takes the
  machine over.

Two more holes are in v0.1.0-beta.4 and v0.1.0-beta.5. They matter when
something you do not trust runs in the machine.

- **GPU machines** (Linux, setting `gpu=native`): the machine could
  overwrite memory of its QEMU on the host. After the update stop and start
  them. Until then: `vmchamp setup gpu=off`, then stop and start.
- **Desktops over VNC** (feature `desktop`, Linux and Mac): the machine
  could overwrite memory of the desktop window's program on the host. After
  the update close the window and open it again. Until then use another
  viewer, e.g. TigerVNC: `VMCHAMP_VNCVIEWER=/usr/bin/vncviewer vmchamp start
  --desktop`.
- Not affected by these two: machines without a GPU and without a desktop,
  and older releases.

### ⚠️ Before you update

- **Every machine is made anew once**, vm and container, at its next stop
  and start: `/work` and your home stay, everything else on its disk is lost
  (packages you installed by hand, Docker's images and volumes). Save what
  you need first. `vmchamp start` asks before; `vmchamp start --no` keeps the
  old machine for now.

### 🐧 Kernel updates in a vm

- `apt upgrade`, `dnf upgrade` or `pacman -Syu` in a vm now bring a new kernel
  too. It runs after `vmchamp stop` and `vmchamp start`. One that does not
  boot is given up, and the old one starts. (Not `alma8`.)
- After a crash `vmchamp logs --console --previous` shows the kernel's last
  words.

### 🍴 Copy a project on the same host (experimental)

```bash
vmchamp fork -m myapp --name fedora ~/src/myapp-fedora
vmchamp setup -m ~/src/myapp-fedora distro=fedora
vmchamp start -m ~/src/myapp-fedora
```

- To try another Linux or a big change beside the original. Home, settings,
  network rules and logins of `vmchamp auth` go along.

### 🔑 The login for Claude Code (experimental)

- Claude Code no longer asks for a login in a machine that has the one of
  `vmchamp auth`: it is handed over before `auth add` and `start` return.
- `vmchamp auth claude status` shows what happened to the login in each
  machine, and what to do. The program you install yourself; vmchamp says so
  where it is missing.

### 🍏 On a Mac

- The feature `nix` works, in vms and containers.
- `vmchamp-code`, `-zed`, `-cursor` and `-jetbrains` find the app without its
  shell command.
- Root in a vm can no longer find out, through a symlink in a shared folder,
  which files exist on the Mac.

### ✨ Also new

- `vmchamp-code` opens VSCodium when VS Code is not there.
- The process that handles a machine's network traffic is locked in: it
  reads none of your files and starts no program. If it dies, a vm on Linux
  gets it back within seconds.
- `du` and `find` over big directories in a vm no longer break its shared
  folders.

## v0.1.0-beta.5 — 2026-12-27

Everything new since v0.1.0-beta.4: what you need to do, then what you
can try.

### 📦 Which file?

- 🐧 **Linux:** [vmchamp-linux-amd64](https://github.com/wubbl0rz/VmChamp/releases/download/v0.1.0-beta.5/vmchamp-linux-amd64)
- 🍏 **Mac** (Apple Silicon): [vmchamp-darwin-arm64](https://github.com/wubbl0rz/VmChamp/releases/download/v0.1.0-beta.5/vmchamp-darwin-arm64)
- **Better:** the [apt or dnf repo or the AUR](https://github.com/wubbl0rz/VmChamp/blob/master/guide/install.md);
  upgrade with `vmchamp self upgrade`.
- Everything else is for checking downloads, builds and licences.

### ⚠️ Before you update

- **Container machines are made anew once**, at their next stop and
  start: `/work` and your home stay, everything else is rebuilt (Docker
  data too). vm machines keep their disk; only those with the feature
  `desktop` or `desktop-gpu` are rebuilt the same way.
- **`desktop` and `desktop-gpu` no longer go together.** Has a project
  both, `start` asks you to take one.
- **apt and dnf users:** the package repos had stayed at beta.2 until
  December 26. A normal update brings you here.

### ⌨️ The desktop types what you type

- Shift, AltGr and dead keys (`´` `^`) work in the desktop window again.
  In beta 4 capitals came out small and AltGr+Q gave `q`.
- Held keys repeat, and the desktop takes your keyboard layout from the
  first key on.
- On a Mac the right Option key types the Mac's characters (`|`, `@`,
  `~`), the left one is Alt. Cmd+C and Cmd+V work in the terminal.

### 🍏 USB on a Mac

- `vmchamp setup` lists devices behind a USB-C hub, and `vmchamp status`
  says why a device is not attached. Audio and video devices do not work
  in a vm. Thanks to thurti for testing.

### 📋 Templates: set up once, use again

```bash
vmchamp setup --save web        # this project's settings and network rules
vmchamp start --from web        # a new project with them
```

- `setup --from web` opens the form already filled in; `--from` and Tab
  shows your templates. Built in: `gpu-desktop`.

### 🐢 arm64 machines on an x86-64 Linux host (experimental)

```bash
vmchamp setup arch=arm64 distro=debian
vmchamp start
```

- Emulated, for testing arm64 builds: about 20-30x slower than your CPU.
  The first start takes around ten minutes. vm only; nothing is
  installed on the host.

### 📦 Take a project with you (experimental)

```bash
vmchamp fork --save myapp.vmchamp
vmchamp fork --from myapp.vmchamp ~/src/myapp
```

- Packs the project, its home, settings and network rules into one file;
  the machine is built anew on the other host. The file holds the ssh
  keys and logins of the home: keep it private.

### ✨ Also new

- `vmchamp start -- make test` runs one command in the machine and gives
  you its exit code.
- `vmchamp ls` and `vmchamp status` show the disk a machine uses.
- `vmchamp setup` has a `gpu` row under advanced.
- With network `filtered`, mise installs signed tools such as Codex
  (rules for `@mise` and `@github`).
- Every `vmchamp-notify` pops up again on Linux.

## v0.1.0-beta.4 — 2026-12-19

Everything new since v0.1.0-beta.3: what you need to do, then what you
can try.

### ⚠️ Before you update

- **Your machines rebuild once.** The first `vmchamp start` asks
  `app has updates (…). Rebuild it?` – `/work` and your home stay,
  everything else is rebuilt (Docker data too).
- **`start --desktop` no longer runs TigerVNC:** vmchamp brings its own
  viewer. Ctrl+Alt+F is fullscreen.
- **xterm in the desktop** copies to your clipboard with Ctrl+Shift+C
  (paste: Ctrl+Shift+V), no longer on every selection.

### 🍏 macOS (preview)

```bash
curl -fLO https://github.com/wubbl0rz/VmChamp/releases/latest/download/vmchamp-darwin-arm64
mkdir -p ~/.local/bin && install -m755 vmchamp-darwin-arm64 ~/.local/bin/vmchamp
vmchamp start
```

- Apple Silicon, macOS 15 or newer. vm machines run on libkrun, built
  in, no Docker needed; container machines on Colima, OrbStack or Docker
  Desktop. Thanks to thurti, whose PR 29 started the port.
- `start --desktop` opens the desktop of a Debian or Ubuntu vm machine
  in vmchamp's window, with the clipboard both ways and Cmd+C/V as on a
  Mac; container machines and other distros use TigerVNC.
- `vmchamp mounts open` shows a machine's files in Finder (no macFUSE,
  no sudo). USB devices reach vm machines over USB/IP.
- What a Mac cannot do (x86-64 machines, `arch`/`cachyos`/`alma8` as a
  vm, a 3D desktop): guide/macos.md.

### 🖥️ The desktop

- One viewer for every desktop, vmchamp's own: it follows the window's
  size, takes your keyboard layout, and in fullscreen your shortcuts go
  to the machine.
- Copy and paste both ways; the machine's copies reach your clipboard
  only while its window has the focus.
- On a host without a GPU (in a VM, X11 or Wayland) it draws only what
  changed, without OpenGL: a fraction of the CPU it needed before.

### 🎮 The host's GPU in a vm (experimental, Linux, AMD)

```bash
vmchamp setup gpu=native features=desktop-gpu distro=cachyos
vmchamp start --desktop
```

- A vm gets your AMD GPU (virglrenderer native context): the guest runs
  the real Mesa driver, close to native speed.
- `desktop-gpu`: CachyOS's KDE Plasma on that GPU, in vmchamp's viewer.

### 🧰 Smaller things

- `setup` and `self status` show an installed engine that is not running.
- `vmchamp fork` copes with a chatty ~/.bashrc and ssh config extras,
  leaves the Claude Code and Codex logins out, and cleans up at Ctrl-C.
- `vmchamp start` shows each step while a login is renewed.

## v0.1.0-beta.3 — 2026-12-16

Everything new since v0.1.0-beta.2: what you need to do, then what you
can try.

### ⚠️ Before you update

- **Your machines rebuild once.** The first `vmchamp start` asks
  `app has updates (…). Rebuild it?` – `/work` and your home stay,
  everything else is rebuilt (Docker data too).
- **A machine that is still running** keeps working; stop and start it
  once to get the new parts.
- **The setting `ssh_agent` is gone.** A machine no longer gets your
  whole ssh agent: give it the keys it needs with `vmchamp auth ssh add`
  (below).
- **Scripts that match vmchamp messages:** some wording changed (no
  `'s` on thing words), the meaning is the same.
- **A second setup** (`VMCHAMP_DIR`): its container machines made before
  this release are no longer its own; remove them with
  `docker rm -f vmchamp-NAME` and start again. Its vm machines made
  before are not listed any more.

### 🔑 One login for all your machines (experimental)

```bash
vmchamp auth claude login                      # log Claude Code in, once
vmchamp auth codex login                       # the same for OpenAI's Codex CLI
vmchamp auth add claude codex                  # this machine gets them, within seconds
vmchamp auth                                   # who is logged in, which machine has what
```

- The login lives in a small login machine, `vmchamp-auth`, that only
  vmchamp starts, stops and changes. The official, unmodified CLIs
  (Claude Code, Codex) log in and renew the token there: vmchamp never
  talks to Anthropic or OpenAI itself.
- Your machines get only the short-lived token, never the one that
  renews it. vmchamp keeps no copy of either: it passes the token on in
  memory and never sits between the CLI and Anthropic or OpenAI.
- In network mode `filtered`, `auth add` names the rule a machine needs.
- Experimental: it may break with an update of the tool. I'm no lawyer:
  vmchamp hands your own login to your own machines, and only the
  unmodified tool uses it. Anthropic and OpenAI have not explicitly said
  whether this is allowed or not. Use at your own risk, and read
  `vmchamp auth --help` first.

### 🔏 ssh keys per machine

```bash
vmchamp auth ssh add ~/.ssh/github             # this machine may use this key
vmchamp auth ssh add --confirm ~/.ssh/id_ed25519   # … and asks before each use
```

- A machine sees and uses only the keys you gave it. It can sign with
  them, it cannot read or copy them.
- With `--confirm` you get a notification with two code words; type
  `vmchamp-confirm WORD-WORD` to allow that one use. Four wrong codes
  lock the keys of that machine for a minute, then longer.

### 🌐 Network and filter

- An agent in the machine can ask for up to 10 rules at once
  (`vmchamp-info filter ask`). You decide them together in
  `vmchamp filter`; `status` and `ls` say how many are open.
- New groups for rules: `@codex`, `@codex-run`, `@antigravity`.

### 🚀 Start

```bash
vmchamp scratch -m try -d network=internet distro=fedora   # no form, no terminal needed
vmchamp start -d -y                            # a new project with the proposed settings
```

- A vm starts faster (ssh is up about 0.8 s sooner).
- setup has a row `logins`, and its engine row always shows docker and
  podman, with a short why when one cannot be used.
- `vmchamp mounts open <Tab>` completes the path in the machine.

### 🩹 Fixed

- A vm that QEMU paused because the disk of the host was full could be
  neither stopped nor started: `stop` ends it, `start` continues it once
  there is space again.
- Container machines of two setups (`VMCHAMP_DIR`) on one Docker or
  Podman no longer take each other for their own.
- `podman run` in a container machine no longer fails now and then with
  "controller pids is not available".
- vm: a `git status` in the machine right after a commit on the host
  could write an old index back.
- More in [CHANGELOG.md](CHANGELOG.md).

### 📦 Which file?

- **Most people need none:** install from the apt or dnf repo or the AUR
  (see the README), and upgrade with `vmchamp self upgrade`.
- **By hand:** `vmchamp-linux-amd64` is the program, one static file; or
  take the `.deb` or `.rpm`.
- `SHA256SUMS` and `SHA256SUMS.minisig2` check a download.
- The rest (`vmassets`, `viewer`, sources, `THIRD-PARTY-GO.txt`,
  `vmchamp-repo`) is for builds, licences and the package repos.

## v0.1.0-beta.2 — 2026-12-12

Everything new since the first beta (v0.1.0-beta), in one place: what you
need to do, then what you can try.

### ⚠️ Before you update

- **Your machines rebuild once.** The first `vmchamp start` asks
  `app has updates (features or base). Rebuild it?` – `/work` and your
  home stay, everything else is rebuilt (Docker data too).
- **Settings are TOML now** (`~/.config/vmchamp/projects/NAME-….toml`,
  `~/.config/vmchamp/config.toml`). Old `.conf` files are not read: run
  `vmchamp setup` once per project.
- **ssh is `ssh NAME.vmchamp`** (root: `ssh root.NAME.vmchamp`). A
  second setup (`VMCHAMP_DIR`, another `XDG_CONFIG_HOME`) names its
  machines `ssh NAME.ID.vmchamp`.
- **`vmchamp help X` is gone:** use `vmchamp X --help`.
- **A machine is named with `-m`:** `vmchamp start -m app`, not
  `vmchamp start app`.
- **The network mode changes only in `vmchamp setup`:** `vmchamp network`
  and `--for` are gone.
- **`vmchamp filter blocked` is gone:** what was blocked is in
  `vmchamp filter` (`x` there clears it); scripts use
  `vmchamp unattended blocked`.
- **zsh completion:** run `vmchamp completion --install` again and delete
  an old vmchamp block in `~/.zshrc`.

### 🔌 USB devices

```bash
vmchamp setup                                  # line "devices …": type to search, space picks
vmchamp setup devices=0fcf:1009:A1B2           # without the form (vendor:product:serial)
```

Unplug and plug it in again: the machine gets it back (VM, container on
Docker). A device owned by root: setup asks to add a USB access rule
for it (with sudo, in a vmchamp file only); `vmchamp self repair`
removes the rules no project uses any more.

### 🖥️ Desktop

```bash
vmchamp features add desktop                   # Xvnc and IceWM in the machine
vmchamp start --desktop                        # a VNC window beside the shell, no TCP port
```

The viewer is built in. In the machine, programs show on it with
`DISPLAY=:20`.

### 🎛️ Setup

```bash
vmchamp setup                                  # the form
vmchamp setup cpus=4 memory=8G features=docker,mise
vmchamp setup memory=<Tab>                     # values, the saved one first
```

- A grey note beside every value, buttons at the bottom
  (`[ Save and start ]`, `[ Save and restart ]`, `[ Save ]`), Esc cancels.
- On a container: pick the engine (Docker or rootless Podman); a change
  moves the machine, `/work` and your home stay.

### 🌐 Network and filter

```bash
vmchamp setup network=filtered                 # only what your rules allow, now
vmchamp setup network=internet-until-stop      # open up until the next stop
vmchamp filter                                 # what was blocked: Enter allows it
```

- `vmchamp status`, the prompt and `vmchamp-info` show the mode, also
  "until stop".
- `internet` is the default everywhere.
- An agent in the machine can ask for a rule
  (`vmchamp-info filter ask`); you allow or deny it in `vmchamp filter`.

### 📂 Folders between host and machine

```bash
vmchamp mounts add ~/dotfiles                  # a host folder in the machine, read-only, live
vmchamp mounts add --global ~/skills           # in every machine
vmchamp mounts open ~/src ~/mnt/src            # a machine folder on the host (sshfs, noexec)
vmchamp mounts                                 # both directions
```

In the machine: `/vmchamp/host/home/you/dotfiles`. It warns before
`~/.ssh`, `~/.gnupg` or your whole home.

### 🧩 Features and your own setup

```bash
vmchamp features add nix                       # nix and devbox, the store survives a rebuild
vmchamp setup                                  # last line "custom setup …": your own script
```

- **custom setup:** `run_layer` (as root, once, cached: packages) and
  `run_user` (as you, with `/work`). A syntax error reopens the editor
  with the error on top. Its log: `vmchamp logs --custom`.
- In the machine: vim keeps no swap files in `/work`; docker and podman
  work side by side; `vmchamp-forward --help` names the ports' services.

### 🔔 Notifications

In the machine:

```bash
vmchamp-notify build done
make 2>&1 | tail -1 | vmchamp-notify -
```

Desktop notification on your host, or over ssh to your terminal (OSC 777,
through tmux). Off: `vmchamp setup notify=no`.
A warning when `/work/.git` gets something git would run (hooks,
`core.pager`, …).

### 📜 Logs

```bash
vmchamp logs --console -f                      # the boot, also for containers
vmchamp logs -f --all                          # all machines, mixed, coloured by name
```

### 🎨 Look

- A **logo of the day** in the machine's login greeting: a coffee on
  Monday, a sleeping cat on Saturday, a tree on the Advent Sundays, … and the
  week's dots under it (●●●○○○○: Wednesday).
- Light terminal? `vmchamp self config theme=light`.
- Every `--help` fits a screen; the long pages are the
  [guide](https://github.com/wubbl0rz/VmChamp/tree/master/guide), also
  in your terminal: `vmchamp help --guide`. Which Linux a machine can
  run: [distros](https://github.com/wubbl0rz/VmChamp/blob/master/guide/distros.md).
- 🎬 **The demo:** [13 things vmchamp can do](https://github.com/wubbl0rz/VmChamp/blob/master/DEMO.md),
  a short video each.

### ⬆️ Install and upgrade

`.deb`, `.rpm`, the AUR (`vmchamp-bin`) and apt/dnf repos (see the
README). `vmchamp self upgrade` names your package manager's command.

🧪 Experimental: `vmchamp move` and `fork` (projects to another folder
or host), `vmchamp-notify --popup`.
