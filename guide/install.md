# Install

vmchamp is one static binary for Linux on x86-64. Install it as the
binary, or as a package from the apt or dnf repo or the AUR. For a Mac
with Apple Silicon: see [macOS](#macos).

For Nix, see [Nix and NixOS](#nix-and-nixos).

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

## Nix and NixOS

The flake supports VMs and containers on x86-64 Linux and Apple Silicon
Macs (macOS 15 or newer). On ARM64 Linux, use Docker or rootless Podman
for containers.

Choose a [release](https://github.com/wubbl0rz/VmChamp/releases) that includes
`flake.nix` and replace `<release-tag>` with its full tag, including the leading
`v`. To try VmChamp:

```bash
nix run 'github:wubbl0rz/VmChamp/<release-tag>' -- --help
```

For a system-wide install on NixOS, add this input to your configuration flake:

```nix
inputs.vmchamp.url = "github:wubbl0rz/VmChamp/<release-tag>";
```

Add `vmchamp` to your flake's `outputs` arguments and include this entry in
your host's module list:

```nix
({ pkgs, ... }: {
  environment.systemPackages = [ vmchamp.packages.${pkgs.stdenv.hostPlatform.system}.default ];
})
```

## macOS

> **Preview.** macOS support is new. It is less tested and less polished
> than Linux. Please report what breaks.

For Macs with Apple Silicon (M1 and later) and macOS 15 or newer. Machines
are VMs, built in (no Docker needed), or containers on Colima, OrbStack or
Docker Desktop. Tested on an M4 with macOS 27. How both work and what a Mac
lacks: [macOS](macos.md).

```bash
cd "$(mktemp -d)"
curl -fL --remote-name-all https://github.com/wubbl0rz/VmChamp/releases/latest/download/{vmchamp-darwin-arm64,SHA256SUMS,SHA256SUMS.minisig2}
mkdir -p ~/.local/bin
install -m755 vmchamp-darwin-arm64 ~/.local/bin/vmchamp
vmchamp self status
```

Optional: verify it with minisign 2 (`brew install minisign`):

```bash
KEY="U0xfGBbPLWwyTZZ/LSDnvTdr/rksLI3FM5+oNnsp67AfGdtZ8vcFVp7n"
minisign -Vm SHA256SUMS -x SHA256SUMS.minisig2 -P "$KEY" && shasum -a 256 -c --ignore-missing SHA256SUMS
```

- **`vmchamp` not found:** macOS does not have `~/.local/bin` in the `PATH`.
  Add `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc`.
- **Update:** `vmchamp self upgrade`, which verifies the signature first.
- **Completion:** `vmchamp completion --install`. zsh works as it is; bash
  needs bash 4 or newer, and macOS's own is 3.2 (`brew install bash
  bash-completion@2`).

### Gatekeeper

vmchamp is signed ad hoc, not with an Apple Developer ID, and not
notarized. macOS checks that only for files marked as downloaded
(quarantined):

- what `curl` fetched, or you built yourself, has no mark and just runs;
- a browser marks its downloads, and so does AirDrop. macOS then refuses to
  open vmchamp. If you trust where the file is from, take the mark off:

```bash
xattr -d com.apple.quarantine ~/.local/bin/vmchamp
```

Do that for this one file only. Do not turn Gatekeeper off.

### Build it

Building needs Xcode or its command line tools (`xcode-select --install`),
`xz` (`brew install xz`) and [Go](https://go.dev/dl/); it fetches the version in `go.mod` itself if
yours is older.

```bash
git clone https://github.com/wubbl0rz/VmChamp.git && cd VmChamp
./build.sh
mkdir -p ~/.local/bin
install -m755 build/vmchamp ~/.local/bin/vmchamp
```

- **The vm helper** (`vmchamp-krun`, with libkrun) comes from a
  release, checked against the sum in git. One that no release has yet
  is built with `VMASSETS_BUILD=1 ./build.sh`, which needs
  [Rust](https://rustup.rs) in exactly the version `RUST_VERSION` in
  `tools/vmassets-darwin/build.sh` names. The result must be the recorded
  one, byte for byte; with other Xcode or Go versions than recorded it
  stops and shows the difference, and `VMASSETS_UPDATE=1` beside `VMASSETS_BUILD=1` records yours.
- **`built without the vm backend's helper`:** this vmchamp has no VMs, only
  containers.

## The repos' key

The apt and dnf repos are signed with the key
`E0A7 1317 3B13 2B2A A0EE 6D32 5EF1 CA5F B28F 6009`; dnf shows it when
it imports the key. Check it before the installation:

```bash
curl -fsSL https://wubbl0rz.github.io/VmChamp/vmchamp.asc | gpg --show-keys
```

With a package, updates come with your package manager, and the guide's
pages are man pages: `man vmchamp`, `man vmchamp-start`, …
