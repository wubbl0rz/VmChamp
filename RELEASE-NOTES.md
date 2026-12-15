# Release notes

What each vmchamp release brings, newest first: what you need to do,
then what you can try. Every change is in [CHANGELOG.md](CHANGELOG.md).

## Unreleased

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
