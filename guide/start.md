# vmchamp start

Start the project machine, building it if needed, and connect with ssh.

## Usage

```text
Usage: vmchamp start [options] [KEY=VALUE...] [-- COMMAND [ARG...]]

Start the project machine and connect with ssh in /work, or run COMMAND
there. A new one asks its settings, or takes the KEY=VALUE of setup.

Options:
  -d, --detach            start it, no ssh session (needed without a terminal)
  -t, --tty               with -- COMMAND: give it a terminal (an editor, top)
  -y, --yes               do not ask; a new machine takes the proposed settings
  --from NAME             a new machine takes the settings of template NAME
  --no                    answer no to each question: keep the machine as it is
  --recreate              rebuild the machine on the newest base; keep the home
  --desktop               show its desktop too (feature desktop or desktop-gpu)
  --no-viewer             with --desktop: only forward it, until Ctrl+C
  --verbose               show the full build output
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp start -m ~/src/app -- go test ./...
  vmchamp start -d network=filtered features=docker
  vmchamp start --desktop
```

### Which project

A project is a directory: the current one, or the one `-m` names (also
`--machine`), as every command that works on a machine takes it: `vmchamp
start -m app`, `vmchamp stop -m ~/src/app`. vmchamp does not search parent
directories. A word with `/` or `.` is a directory. Any other word is first a
machine name (`vmchamp ls`), then the name in the saved settings of a project
that has no machine yet, then a directory, then a scratch machine. Write
`./name` for a directory that has the name of another project. Other words never name
the machine: `vmchamp start app` is refused with the `-m` line to use.

### Your user

Run vmchamp as your own user. As root every command refuses, except
`completion`, `skill` and `self upgrade`. The machine user has your uid and
group, so files in `/work` and the home stay yours.

- The vm backend needs you in group `kvm` (on a Mac in none).
- The container backend needs group `docker`, or rootless Podman:

```sh
systemctl --user enable --now podman.socket
loginctl enable-linger $USER
```

### The first start

The first start asks the settings ([setup](setup.md)); its form's buttons are
`[ Save and start ]` and `[ Save ]`, which saves without starting.
`KEY=VALUE` (the [keys](setup.md#keyvalue) of setup) gives them without the form
and takes the proposal for the rest; `--yes` alone takes the whole proposal:
`vmchamp start -d network=filtered features=docker`, `vmchamp start -d -y`.
`--from NAME` takes the settings and network rules of a
[template](setup.md#templates), in the form or with `--yes` or `KEY=VALUE`
as they are. `network=…-until-stop` is for a running machine only.
Without a terminal one of the two is needed, else start fails naming both.
Once a machine has settings, `KEY=VALUE` and `--from` on start are errors:
`vmchamp setup` with the same changes them.

The first start then builds the base image, shared by all projects with the same
Linux, timezone and locale, plus a cached layer for the features and one for the
custom setup of the project. A mirror slower than 200 KB/s for 20 seconds gets a warning.

### Outdated machines

A machine is outdated when its settings, its features, a feature file or the
`run_layer` of its custom setup changed, or a new vmchamp changes what goes into machines.

- A running outdated machine is used as it is. Stop and start it to replace it.
- A stopped one is replaced after asking. Without a terminal start fails,
  unless `--yes` or `--no` answers.
- A new machine keeps `/work` and the home (they live on the host). Everything
  else is lost, Docker's data too.
- No new machine is needed for the ssh key, git identity, CPUs, memory, a larger
  disk, nested, balloon or the network mode. A disk only grows. A vm also
  takes mounts and devices without a new one; a container is replaced for
  them.

### --recreate

`start --recreate` replaces a stopped machine without asking: from the newest
base, with fresh feature layers. `/work`, the home and the settings stay;
everything else is lost. A running machine is refused. To refresh the bases
themselves, see [self rebuild](self.md). When the image is older than 7 days,
start offers a rebuild: `y` now, `n` next time, `w` in 7 days.

### Without a terminal

What start does never depends on a terminal: without one it needs `--detach`
(start the machine, print the ready line, no ssh session) or a command
([`-- COMMAND`](#run-a-command)) and `--yes` where it
would ask (a new machine: `--yes` or `KEY=VALUE` for its settings); otherwise
it fails and names the flag. `--no` answers no to each
question instead: the machine stays as it is (an old base, a newer one, an
outdated machine), and start prints the command that would change it.

### Run a command

`vmchamp start -- COMMAND [ARG...]` starts the machine as start does (building
it if needed), then runs COMMAND in `/work` instead of the interactive shell,
and exits with its exit code:

```sh
vmchamp start -- make test
vmchamp start -m ~/src/app -- go test ./...
vmchamp start network=filtered -- npm ci   # a new machine: KEY=VALUE before --
echo hi | vmchamp start -- cat
```

- Everything after `--` is the command, word by word: vmchamp quotes each word
  for the shell in the machine, so spaces, quotes, `$` and `*` arrive as you
  typed them. For shell syntax in the machine (pipes, `&&`, `$VAR`), run a
  shell: `vmchamp start -- sh -c 'make && make install'`.
- It runs through your login shell (`bash -lc`): the `PATH` and environment of
  a session, without the greeting.
- stdin, stdout and stderr are the command's. What vmchamp prints while it
  starts the machine (progress, questions, the ready line) goes to stderr, so
  `vmchamp start -- cat file > out` writes only the command's output.
- The command gets no terminal, whether or not there is one here: its output
  stays plain bytes. `-t` (`--tty`) gives it one, for an editor or `top`.
- It needs no terminal: without one, a question start would ask fails and
  names the flag (`-y`, `--no`). With `--desktop` the desktop's window opens
  too and stays when the command ends; `--no-viewer` does not go with `--`.
- The machine keeps running after the command, with or without `-d`. To get
  your prompt back at once, use your shell: `vmchamp start -- make &`.
- Exit codes: the command's; 255 when vmchamp fails before the command runs
  (a usage error too), when ssh fails, or when the command is killed by a
  signal (as ssh reports it); 130 on Ctrl+C while the machine starts.
- `vmchamp scratch -m NAME -- COMMAND` does the same in a scratch machine, in
  its home.

### The desktop

With the feature [desktop](features.md#built-in-features)
(`vmchamp features add desktop`), `start --desktop` opens the machine
desktop in a VNC viewer window too, beside the ssh session. Plain `start`
never opens one.

| command | ssh session | viewer |
|---|---|---|
| `start` | yes | no |
| `start --desktop` | yes | yes |
| `start -d --desktop` | no | yes (needs no terminal) |
| `start --desktop --no-viewer` | no | no: forwards it until Ctrl+C |

- The window and the session are apart: closing the window keeps the shell,
  leaving the shell keeps the window. The desktop keeps running in the machine
  until it stops (`vmchamp-desktop stop` in the machine ends it sooner); the
  next `--desktop` finds it as it was.
- A stopped machine is started first. Without the feature, `--desktop` fails
  before anything starts and names `vmchamp features add`.
- No TCP port anywhere: Xvnc listens on a Unix socket (0600) in the machine,
  ssh forwards it to a new socket in `$XDG_RUNTIME_DIR/vmchamp/desktop` (0700)
  on the host, and the viewer opens that socket. The desktop asks no password:
  only you can open either socket.
- The viewer: `VMCHAMP_VNCVIEWER`, else vmchamp's own (`vmchamp-gpuview`,
  built in, the same window as for a [GPU machine](#the-desktop-of-a-gpu-machine);
  Wayland and X11, needs glibc 2.34+ and the host's GL driver), else the
  host's `vncviewer` (TigerVNC). In vmchamp's, what you copy in the machine
  lands in the host's clipboard (never its selection, what a middle click
  pastes), but only while the window has the keyboard focus: a copy made
  while you work elsewhere is dropped, so the machine cannot replace what
  you copied on the host. Text from the host goes in when you press Ctrl+V,
  Ctrl+Shift+V or Shift+Insert in the window. With `clipboard = "no"`
  neither. Ctrl+Alt+F switches fullscreen on and off; in fullscreen the
  keyboard is the machine's (Super, Alt+Tab, Alt+F4, Print go there; the
  VT switch and what the desktop keeps for itself stay the host's; on
  Wayland it may ask once). On a host without a
  GPU (Mesa's llvmpipe), X11 or Wayland, it draws without OpenGL, only what
  changed: a fraction of the CPU (`VMCHAMP_GPUVIEW_RENDER=gl` or `soft`
  chooses).
- The keyboard: each `start --desktop` gives the desktop your host's layout
  and variant (KDE's or GNOME's setting, else the system's), the plain
  layout where the machine does not know the variant. A held key repeats as
  on the host, but not an accent key (`´`) or a paste key.
- Without a display (`DISPLAY` and `WAYLAND_DISPLAY` unset, as over ssh)
  `--desktop` fails and names `--no-viewer`.
- On a Mac the viewer is the same `vmchamp-gpuview`, part of the vm
  bundle, with the Cmd keys of a Mac and the host's keyboard layout:
  [the desktop on a Mac](macos.md#the-desktop).
- `--no-viewer` prints the host's socket for a viewer of your choice
  (`vncviewer SOCKET`) and holds the forward until Ctrl+C. For programs:
  [unattended desktop](unattended.md#vmchamp-unattended-desktop).

### The desktop of a GPU machine

A vm with `gpu = "native"` ([setup](setup.md#gpu)) and the feature
[desktop-gpu](features.md#built-in-features) shows its own screen instead:
`start --desktop` starts KDE Plasma on the machine's GPU and opens
vmchamp's viewer (`vmchamp-gpuview`) on it. No VNC, no ssh forward: QEMU
hands the viewer the frames the guest's GPU made (dmabufs), and keyboard
and mouse go back the same way, on a socket pair only vmchamp and QEMU
hold.

- Closing the window ends only the viewer; the machine and its desktop keep
  running, and the next `start --desktop` attaches again.
- `--no-viewer` is refused: the frames are buffers on this host's GPU.
- Paste from the host: Ctrl+V, Ctrl+Shift+V or Shift+Insert in the viewer
  first puts the host's clipboard text (up to 1 MiB) into the machine's
  clipboard (wl-copy on Wayland, xclip on X, whichever desktop runs),
  then the key goes on. Only on these keys in the focused
  window, never in the background; the same text is not sent twice, so a
  copy made in the machine in between stays its paste. Copying out: what
  you copy in the machine (Ctrl+C, Ctrl+Shift+C in Konsole; not a mere
  selection) reaches the host's clipboard while the viewer's window has
  the focus, text up to 1 MiB; copies made while it has none are
  dropped. Off both ways with [clipboard](setup.md#settings) `no`.
- The keyboard: the desktop gets your host's layout and variant (KDE's or
  GNOME's setting, else the system's) when it starts; the viewer sends
  keys by their position. The screen follows the viewer's window size.
- Another desktop of your own (as labwc or sway): a drop-in of the unit with
  `ExecStart=/.vmchamp/vmchamp internal guest plasma session COMMAND`
  (`vmchamp-plasma --help`); paste, keyboard and window size work the same.
- The viewer: `VMCHAMP_GPUVIEW`, else the vmchamp one. It needs glibc 2.34 or
  newer and the host's GL driver with EGL (Mesa), on Wayland or X11; no GTK.
  On GNOME's Wayland the window has a title bar only with libdecor
  installed (`libdecor-0-0`, usually there).

### What start checks

Once ssh answers, start checks that the machine cannot reach the LAN or host in
modes `internet` and `filtered`, and nothing at all in `closed`. A machine that
does is stopped. Then it checks the host helper and the clone of `/work`.

Without [clone](setup.md#clone), before the session, start warns of entries in
the `.git` of the project that would make git on the host run a program (hooks,
`core.pager`, filters, ...) and are new or changed since the last check: the
machine could have written them. While the machine runs, its host helper
watches `.git` and shows a desktop notice (`vmchamp · NAME`) within a second
or two of such a change, at most one per 10 seconds; the helper's log has a
line too. `vmchamp stop` checks again and says what no notice told yet (one
still waiting, or no desktop to show it).

### ssh from the host

`ssh NAME.vmchamp` logs in as start does and runs commands:
`ssh NAME.vmchamp 'cd /work && make'`. `ssh root.NAME.vmchamp` logs in as root,
from the host only, with the vmchamp root key in
`~/.local/share/vmchamp/keys` (never the ssh agent). The entries are in a file
of vmchamp that `~/.ssh/config` includes. Every alias ends in `.vmchamp`, so
a project never takes the name of a real host. In the machine, the hostname is
the plain NAME.

With `VMCHAMP_DIR` (or `XDG_CONFIG_HOME`) set, the entries go to a folder of
that setup in `~/.ssh/vmchamp` (`setup-…`, its file `setup` names the
config dir), with an `Include` line of its own. The aliases of its machines carry
the setup ID, the first 4 characters after `setup-`: `ssh NAME.ID.vmchamp`
(`root.NAME.ID.vmchamp`, `open.NAME.ID.vmchamp`), so a project of the same
name in two setups is two hosts, and `ssh NAME<Tab>` still completes. Start,
`vmchamp status` and `vmchamp-info` in the machine show the alias. Two
setups never touch each other's entries. All setups share one ssh key
(`~/.ssh/vmchamp/id_ed25519`).

The machines of such a setup are its own on a shared Docker or Podman too: a
container is named `vmchamp-ID-NAME` there (ID: the 12 characters after
`setup-`; that of the default setup stays `vmchamp-NAME`) and carries the label
`vmchamp.setup=setup-ID`. Every command (`ls`, `start`, `stop`, `rm`,
`auth`, `self status`, …) lists and takes only the machines of its own
setup, so each setup can have a machine of the same name, e.g. its own
login machine `auth`.

`ssh -X NAME.vmchamp` forwards X11 untrusted; `ssh -Y NAME.vmchamp` trusted
(anything in the machine can then read your keystrokes). vmchamp never forwards X11 by itself.

`poweroff` in the machine stops it; `reboot` restarts it.

### Kernel updates in a vm

A newer kernel comes with the machine's own updates (`apt upgrade`,
`dnf upgrade`, `pacman -Syu`). It runs after `vmchamp stop` and
`vmchamp start`; a `reboot` inside keeps the old one. While it waits,
`vmchamp status` shows both:

```text
    kernel     6.12.122+deb13-amd64 · 6.12.123+deb13-amd64 after stop and start
```

- vmchamp takes the newest installed kernel within two minutes of the
  update, or at `vmchamp stop`. A `poweroff` inside right after it is too
  early: that kernel waits one start longer.
- With a kernel that crashes or gets to no login within 2 minutes, the same
  start boots the last one that worked and says so. One that only took too long
  (a busy host?) gets one more try at the next start; then it is given up, and
  `vmchamp status` says it. The next kernel update is tried again, and the
  same one after `sudo /opt/vmchamp/vm-kernel --again` in the machine.
- `vmchamp start --recreate` and any other new machine begin with the kernel
  of their base.
- To stay on a kernel, tell the package manager: `apt-mark hold`,
  `excludepkgs=` in `dnf.conf`, `IgnorePkg` in `pacman.conf`.
- `alma8` keeps the kernel of its base until its machine is made anew.

### Helpers in the machine

Each has `--help` in the machine; `vmchamp-info` lists the first four.

| helper | does | needs on the host |
|---|---|---|
| `vmchamp-open` | open a path in your editor on the host | `VMCHAMP_EDITOR`: `zed`, `vscode` (VS Code, else VSCodium), `cursor` or `jetbrains`; its program on the PATH of `vmchamp start` (a shell alias does not count), on a Mac also the app alone ([macos](macos.md#editors)) |
| `vmchamp-copy` | copy its input to the host's clipboard | wl-copy, xclip, xsel or pbcopy; setting `clipboard` |
| `vmchamp-forward` | forward ports to the host's 127.0.0.1 | `vmchamp status` lists the forwards |
| `vmchamp-notify` | show a notice: "build done", an agent's hook; `-` reads it from stdin | a notification server on the desktop, else your ssh login terminal (OSC 777); setting `notify` |
| `vmchamp-confirm` | answer the question before a use of an ssh key added with `--confirm`: the two code words of the notification | a key from `vmchamp auth ssh add --confirm` ([auth](auth.md#ssh-the-vmchamp-ssh-agent)) |
| `vmchamp-info filter ask` | ask you for a network rule (mode filtered), as an agent does; [you decide](filter.md#asks-from-the-machine) | you answer in `vmchamp filter`; no notice, the agent tells you |

`vmchamp-notify -` reads the text from stdin (the first 4 KiB, what comes in
5 s): `make 2>&1 | tail -1 | vmchamp-notify -`. Without `-` it never reads stdin.

`vmchamp-notify --popup TEXT` (experimental) shows the text in a vmchamp
window with an OK button instead: on the X display of your ssh login to the
host that you used last, else on that of `vmchamp start`. Over ssh it needs
trusted X11 forwarding: `ssh -Y`, or `ForwardX11Trusted yes` in
`~/.ssh/config` (`ssh -X` hides what the window draws with). On a Mac it is
a dialog with an OK button in the session you are logged in to. If no window
shows, the text goes out as a notice.

### The shell

Every interactive bash reads `/etc/vmchamp/bashrc`, which sources
`/etc/vmchamp/bash.d/*.sh`. On Fedora and AlmaLinux a non-login bash reads it
only if your `~/.bashrc` sources `/etc/bashrc`. The login greeting's logo
changes with the day: one per weekday, others on holidays. Your own
`~/.config/fastfetch/config.jsonc` replaces the greeting.
