# Install

vmchamp is one static binary for Linux on x86-64. Install it as the
binary, or as a package from the apt or dnf repo or the AUR. On a Mac you
build it yourself: see [macOS](#macos).

## The binary

```bash
cd "$(mktemp -d)"
curl -fL --remote-name-all https://github.com/wubbl0rz/VmChamp/releases/latest/download/{vmchamp-linux-amd64,SHA256SUMS,SHA256SUMS.minisig2}
install -Dm755 vmchamp-linux-amd64 ~/.local/bin/vmchamp
```

Optional: verify it with [minisign](https://github.com/jedisct1/minisign)
(v2 or newer):

```bash
KEY="U0xfGBbPLWwyTZZ/LSDnvTdr/rksLI3FM5+oNnsp67AfGdtZ8vcFVp7n"
minisign -Vm SHA256SUMS -x SHA256SUMS.minisig2 -P "$KEY" && sha256sum -c --ignore-missing SHA256SUMS
```

If `vmchamp` is not found, add `~/.local/bin` to your `PATH`. Update with
`vmchamp self upgrade` (it verifies the signature first). Shell completion
(bash, zsh, fish): `vmchamp completion --help`.

## Debian, Ubuntu (apt)

```bash
sudo apt update && sudo apt install ca-certificates curl
sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSLo /etc/apt/keyrings/vmchamp.asc https://wubbl0rz.github.io/VmChamp/vmchamp.asc
sudo tee /etc/apt/sources.list.d/vmchamp.sources >/dev/null <<'EOF'
Types: deb
URIs: https://wubbl0rz.github.io/VmChamp/deb/
Suites: ./
Signed-By: /etc/apt/keyrings/vmchamp.asc
EOF
sudo apt update && sudo apt install vmchamp
```

## Fedora, RHEL, AlmaLinux, Rocky Linux (dnf)

```bash
sudo tee /etc/yum.repos.d/vmchamp.repo >/dev/null <<'EOF'
[vmchamp]
name=vmchamp
baseurl=https://wubbl0rz.github.io/VmChamp/rpm/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=https://wubbl0rz.github.io/VmChamp/vmchamp.asc
EOF
sudo dnf install vmchamp
```

## Arch Linux (AUR)

```bash
yay -S vmchamp-bin    # or paru -S vmchamp-bin
```

The package checks the release's sums.

## macOS

For Macs with Apple Silicon (M1 and later) and macOS 14 or newer. Machines
are VMs on Apple's Hypervisor.framework, through
[libkrun](https://github.com/containers/libkrun), which is built in: no
Docker, no Homebrew (only the viewer for `start --desktop` comes from
there). Tested so far on an M4 with macOS 15.6. How it works and what a Mac
lacks: [macOS](macos.md).

### Build it

There is no macOS download, package or Homebrew formula yet. Building needs:

- Xcode or its command line tools (`xcode-select --install`; only the full
  Xcode is tested);
- [Go](https://go.dev/dl/); it fetches the version in `go.mod` itself if yours
  is older;
- for the first build [Rust](https://rustup.rs), in exactly the version that
  `RUST_VERSION` in `tools/vmassets-darwin/build.sh` names.

```bash
git clone https://github.com/wubbl0rz/VmChamp.git && cd VmChamp
VMASSETS_BUILD=1 ./build.sh     # the first time: builds libkrun too
mkdir -p ~/.local/bin
install -m755 build/vmchamp ~/.local/bin/vmchamp
vmchamp self status
```

- **Later builds:** plain `./build.sh`, without Rust. It takes the built
  libkrun from `~/.cache/vmchamp-build`, until a change to it needs a new one.
- **Another Xcode or Go than recorded:** the first build stops and shows the
  difference, as the result must be the recorded one, byte for byte. If only
  the versions of your tools differ, run it with `VMASSETS_UPDATE=1` too. That
  records yours in two files in `tools/vmassets-darwin`.
- **`built without the vm backend's helper`:** this vmchamp has no VMs, only
  containers. Build once with `VMASSETS_BUILD=1`.
- **`vmchamp` not found:** macOS does not have `~/.local/bin` in the `PATH`.
  Add `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc`.
- **Update:** `git pull` and build again. `vmchamp self upgrade` finds no
  build for macOS and says so.
- **A desktop in the machine** (optional): `vmchamp start --desktop` opens it
  in TigerVNC's viewer, which vmchamp does not bring on a Mac. Install it with
  [Homebrew](https://brew.sh); there is nothing to set up, and it adds a
  command, `vncviewer`, not an app in Applications. More:
  [the desktop](start.md#the-desktop).

  ```bash
  brew install tiger-vnc
  ```

- **Completion:** works in zsh. macOS's own bash is too old (3.2), it needs
  bash 4 or newer.

### Gatekeeper

vmchamp is not signed with an Apple Developer ID and not notarized. macOS
checks that only for files marked as downloaded (quarantined):

- what you built yourself or fetched with `curl` has no mark and just runs;
- a browser marks its downloads, and so does AirDrop. macOS then refuses to
  open vmchamp. If you trust where the file is from, take the mark off:

```bash
xattr -d com.apple.quarantine ~/.local/bin/vmchamp
```

Do that for this one file only. Do not turn Gatekeeper off.

### What is different on a Mac

| what | on a Mac |
|---|---|
| USB devices ([devices](setup.md#devices)) | not possible |
| x86-64 machines | not possible: machines are arm64 |
| `arch`, `cachyos`, and `alma8` as a VM | not possible ([limits](distros.md#limits)) |
| `nested` | needs an M3 or later and macOS 15 |
| `/work`, the home and mounts | names ignore case, and more: [a vm on macOS](mounts.md#a-vm-on-macos) |
| a machine's disk file | shrinks when the machine stops, not while it runs |
| `vmchamp mounts open` | Linux only |
| `start --desktop` | no viewer built in: `brew install tiger-vnc`, or use `--no-viewer` ([the viewer](start.md#the-desktop)) |
| `vmchamp-notify --popup` | a notice in the Notification Center instead |
| theme `auto` | cannot ask the terminal, mostly dark: `vmchamp self config theme=light` |
| container machines | need Docker Desktop or the like ([container](setup.md#backend-container)) |

## The repos' key

The apt and dnf repos are signed with the key
`E0A7 1317 3B13 2B2A A0EE 6D32 5EF1 CA5F B28F 6009`; dnf shows it when
it imports the key. Check it before the installation:

```bash
curl -fsSL https://wubbl0rz.github.io/VmChamp/vmchamp.asc | gpg --show-keys
```

With a package, updates come with your package manager, and the guide's
pages are man pages: `man vmchamp`, `man vmchamp-start`, …
