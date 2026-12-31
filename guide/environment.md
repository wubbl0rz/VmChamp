# Environment variables

The variables vmchamp reads. None is needed: without them vmchamp uses its
defaults and the settings of `vmchamp self config` (`~/.config/vmchamp/config.toml`).

## For users

| name | effect | example |
|---|---|---|
| `VMCHAMP_DIR` | keep config, cache and data under this absolute directory instead of the XDG directories; vmchamp then sees only the projects and machines kept there, also on a Docker or Podman it shares with other setups (see [start](start.md)) | `VMCHAMP_DIR=/srv/vmchamp` |
| `VMCHAMP_ENGINE` | `vm` (its only value) ignores the host's Docker or Podman: vm bases build in the builder vm, containers cannot run | `VMCHAMP_ENGINE=vm` |
| `VMCHAMP_EDITOR` | the editor `vmchamp-open` opens in: `zed`, `vscode` (VS Code, else VSCodium), `cursor` or `jetbrains`; unset, the first of them on the host. Set it where `vmchamp start` runs | `VMCHAMP_EDITOR=zed` |
| `VMCHAMP_GPUVIEW` | the viewer `vmchamp start --desktop` opens, instead of the vmchamp one (built in): for a GPU machine (setting `gpu`) it gets `--fd 3 --title NAME` and, unless clipboard=no, `--paste ARG`… (the command that sets the machine's clipboard from stdin) and `--copy ARG`… (the command that prints the machine's copies); for a vm machine on macOS `--krun SOCKET --title NAME` and, unless clipboard=no, `--clip ARG`… (the clipboard channel), else `--no-clipboard`; for a VNC desktop (unless `VMCHAMP_VNCVIEWER` is set) `--vnc SOCKET --title NAME` and with clipboard=no `--no-clipboard` | `VMCHAMP_GPUVIEW=~/src/gpuview` |
| `VMCHAMP_VNCVIEWER` | a VNC viewer `vmchamp start --desktop` opens for a desktop that is not on a machine's own screen, instead of the vmchamp one (built in) or the host's `vncviewer`; it gets TigerVNC options (`-SecurityTypes=None`, on Linux also `-SendPrimary=0 -SetPrimary=0`, with clipboard=no `-AcceptClipboard=0`) and the socket path | `VMCHAMP_VNCVIEWER=/usr/bin/vncviewer` |
| `VMCHAMP_THEME` | `dark` or `light`: the colors when the config's `theme` is `auto`, without asking the terminal | `VMCHAMP_THEME=light` |

Where the files go: [self](self.md#where-vmchamp-keeps-its-files).

### Variables of others that vmchamp honours

| name | effect | example |
|---|---|---|
| `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME` | move the vmchamp config, cache and data (`vmchamp` in each); `VMCHAMP_DIR` wins | `XDG_CACHE_HOME=/var/cache/me` |
| `XDG_RUNTIME_DIR` | holds the running vms' sockets (else `/run/user/UID`, else a directory in `TMPDIR`; on macOS `~/Library/Caches/vmchamp-run`, as macOS cleans `TMPDIR` of files of three days); where the rootless Podman and Docker sockets are looked for | `XDG_RUNTIME_DIR=/run/user/1000` |
| `DOCKER_HOST` | the container engine to use, before the docker context and the default sockets. A container stays on the engine it was made on | `DOCKER_HOST=unix:///run/user/1000/podman/podman.sock` |
| `DOCKER_CONTEXT`, `DOCKER_CONFIG` | the docker context to use, and where its config is (else `~/.docker`) | `DOCKER_CONTEXT=rootless` |
| `DOCKER_TLS_VERIFY` | set (not `0`) with `DOCKER_HOST`: refused, an engine over TLS is on another host | |
| `VISUAL`, `EDITOR` | the editor of `vmchamp self config edit` and `vmchamp features edit`, and of the custom setup in `vmchamp setup`; else vi | `EDITOR="code -w"` |
| `PAGER`, `LESS` | the pager of `vmchamp logs` with a log option, and of the whole guide ([help](help.md)) without `man` (else less); `LESS` unset gets `FRX` | `PAGER=most` |
| `NO_COLOR` | set: no colors, and the terminal is not asked for its background | `NO_COLOR=1` |
| `TERM` | `dumb`: no colors, no spinner, and no setup form: `vmchamp setup` then takes settings as `KEY=VALUE` only (as without a terminal) | `TERM=dumb` |
| `COLORTERM` | `truecolor` or `24bit`: the logo and project names in full color, else 256 colors | `COLORTERM=truecolor` |
| `COLORFGBG` | the terminal's colors (rxvt, Konsole): tells light or dark with theme `auto` | `COLORFGBG=0;15` |
| `SHELL` | the shell `vmchamp completion --install` installs for, without a shell given | `SHELL=/bin/zsh` |
| `ZDOTDIR`, `BASH_COMPLETION_USER_DIR` | where `vmchamp completion --install` puts zsh's and bash's completion | `ZDOTDIR=~/.config/zsh` |
| `TZ`, `LC_ALL`, `LANG` | the timezone and locale a new machine takes from the host | `TZ=Europe/Berlin` |
| `WAYLAND_DISPLAY`, `DISPLAY` | which clipboard tool `vmchamp-copy` uses: wl-copy, else xclip or xsel; with one, a notification server D-Bus starts on demand shows notices. `DISPLAY` (with `XAUTHORITY`) is also the X display of `vmchamp-notify --popup`: that of your last ssh login (`ssh -Y`), else that of `vmchamp start`. `start --desktop` needs one of the two on Linux | |
| `XCURSOR_THEME`, `XCURSOR_SIZE`, `XCURSOR_PATH` | the mouse pointer in the window of `vmchamp-notify --popup` | |
| `DBUS_SESSION_BUS_ADDRESS` | of `vmchamp start`: the session bus whose notification server shows the notices (`vmchamp-notify`, copies); without it `$XDG_RUNTIME_DIR/bus`, else `/run/user/UID/bus` | |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | the proxy of `vmchamp self upgrade` and of the check which source a feature comes from | |
| `TMPDIR` | temporary files | `TMPDIR=/var/tmp` |

## In feature scripts and machines

A feature's script gets `VMCHAMP_FEATURE`, `VMCHAMP_USER`,
`VMCHAMP_FAMILY` (debian ubuntu fedora rhel arch), `VMCHAMP_PKG` (apt dnf
pacman), `VMCHAMP_KIND` (vm container), `ID` and `VERSION_ID`: see
[features](features.md). The `run_layer` and `run_user` of the custom setup get
these too (but `VMCHAMP_FEATURE`), and `VMCHAMP_STAGE` (`layer` or `user`),
`VMCHAMP_SUDO` (`yes` or `no`) and `VMCHAMP_PROJECT` (the machine name):
see [setup](setup.md#custom-setup).

The shell that `vmchamp start` opens in a machine gets `VMCHAMP_THEME`
(`dark` or `light`, the host's): the prompt's, the login greeting's and `vmchamp-info`'s colors.
The machine remembers it for a later plain `ssh NAME.vmchamp`.

## For development

Not needed for normal use: these replace parts of vmchamp, for working on
vmchamp itself.

| name | effect | example |
|---|---|---|
| `VMCHAMP_QEMU` | the qemu-system binary vm machines run, instead of the built-in one | `VMCHAMP_QEMU=/usr/bin/qemu-system-x86_64` |
| `VMCHAMP_VIRTIOFSD` | the virtiofsd that shares `/work` into a vm | `VMCHAMP_VIRTIOFSD=/usr/libexec/virtiofsd` |
| `VMCHAMP_QEMU_DATA` | qemu's data directory (`-L`: firmware, option ROMs) | `VMCHAMP_QEMU_DATA=/usr/share/qemu` |
| `VMCHAMP_QEMU_ARM64` | the qemu-system-aarch64 (with TCG) arm64 vm machines run on an amd64 host, instead of the built-in one | `VMCHAMP_QEMU_ARM64=/usr/bin/qemu-system-aarch64` |
| `VMCHAMP_QEMU_USER_ARM64` | the static qemu-aarch64 the builder vm runs the build steps of an arm64 base with, instead of the built-in one | `VMCHAMP_QEMU_USER_ARM64=$HOME/src/qemu-aarch64` |
| `VMCHAMP_GUEST_BIN_ARM64` | the static linux/arm64 vmchamp arm64 vm machines get, instead of the built-in one | `VMCHAMP_GUEST_BIN_ARM64=$PWD/vmchamp-arm64` |
| `VMCHAMP_VSOCKD` | the vhost-device-vsock of network mode closed; needs the patched vmchamp one | `VMCHAMP_VSOCKD=$HOME/src/vsockd` |
| `VMCHAMP_KRUN` | on macOS: the `vmchamp-krun` that runs vms, instead of the built-in one; needs the entitlement `com.apple.security.hypervisor` | `VMCHAMP_KRUN=$PWD/tools/vmassets-darwin/out/arm64/vmchamp-krun` |
| `VMCHAMP_UPGRADE_URL` | where `vmchamp self upgrade` fetches releases (a mirror, a test server); the release key's signature still decides | `VMCHAMP_UPGRADE_URL=http://127.0.0.1:8000` |
| `VMCHAMP_CONSOLE_MAX` | the size in bytes at which the vm's console log rotates (default 8 MiB) | `VMCHAMP_CONSOLE_MAX=65536` |
| `VMCHAMP_POPUP_SCALE` | the scale of the vmchamp window (`vmchamp-notify --popup`, experimental), 1 to 3, instead of the display's `Xft.dpi` / 96 | `VMCHAMP_POPUP_SCALE=2` |
