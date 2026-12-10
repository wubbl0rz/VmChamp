<div align="center" width="100%">
    <img src="https://raw.githubusercontent.com/wubbl0rz/assets/master/vmchamp/cutekatzer.png" width="350" />
</div>

<div align="center" width="100%">
    <h2>VmChamp</h2>
    <p>Simple and fast sandboxed VMs and containers for your projects, quick tests and AI agents. Single static binary, no dependencies. Rewritten in Go 🐹 (not in Rust 🦀). Currently Beta.</p>
    <a target="_blank" href="https://github.com/wubbl0rz/VmChamp/releases"><img src="https://img.shields.io/github/v/release/wubbl0rz/VmChamp?display_name=tag&include_prereleases" /></a>
    <a target="_blank" href="https://github.com/wubbl0rz/VmChamp/blob/master/LICENSE"><img src="https://img.shields.io/github/license/wubbl0rz/VmChamp" /></a>
    <a target="_blank" href="https://github.com/wubbl0rz/VmChamp/stargazers"><img src="https://img.shields.io/github/stars/wubbl0rz/VmChamp" /></a>
    <a target="_blank" href="https://github.com/wubbl0rz/VmChamp/commits/master"><img src="https://img.shields.io/github/last-commit/wubbl0rz/VmChamp" /></a>
</div>

<p align="center">
    <br>
    <img src="https://raw.githubusercontent.com/wubbl0rz/assets/master/vmchamp/demo.gif" alt="vmchamp demo: vmchamp start in a project dir, ready in under a second, inside the machine with the project in /work" width="100%" />
</p>

## Prerequisites

- Linux on x86-64
- For VMs: virtualization turned on in the BIOS/UEFI. Your user needs access to /dev/kvm.
- Or containers: Docker or rootless Podman

## Install

Just grab the latest `vmchamp-linux-amd64` from [releases](https://github.com/wubbl0rz/VmChamp/releases) manually, or run:

```bash
cd "$(mktemp -d)"
curl -fL --remote-name-all https://github.com/wubbl0rz/VmChamp/releases/latest/download/{vmchamp-linux-amd64,SHA256SUMS,SHA256SUMS.minisig2}
install -Dm755 vmchamp-linux-amd64 ~/.local/bin/vmchamp
```

Optional: verify with [minisign](https://github.com/jedisct1/minisign) (v2+):

```bash
KEY="U0xfGBbPLWwyTZZ/LSDnvTdr/rksLI3FM5+oNnsp67AfGdtZ8vcFVp7n"
minisign -Vm SHA256SUMS -x SHA256SUMS.minisig2 -P "$KEY" && sha256sum -c --ignore-missing SHA256SUMS
```

If `vmchamp` is not found, add `~/.local/bin` to your `PATH`.

Shell completion (bash, zsh, fish): `vmchamp completion --help`.

Update with `vmchamp self upgrade` (it verifies the signature first).

<details>
<summary>RPM/DEB/AUR Repo</summary>

The repos gpg fingerprint is: `E0A7 1317 3B13 2B2A A0EE 6D32 5EF1 CA5F B28F 6009`; dnf/yum shows it when it imports the key. You can check it before the installation:

```bash
curl -fsSL https://wubbl0rz.github.io/VmChamp/vmchamp.asc | gpg --show-keys
```

### Debian, Ubuntu (apt)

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

### Fedora, RHEL, AlmaLinux, Rocky Linux (dnf)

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

### Arch Linux (AUR)

```bash
yay -S vmchamp-bin    # or paru -S vmchamp-bin
```

Updates come with your package manager. Man pages: `man vmchamp`, `man vmchamp-start`, ...

</details>

## Usage

The first start takes a few minutes because it builds the image once.

Quickly start a test machine from anywhere:

```bash
# starts a throwaway machine for testing and connects to it
vmchamp scratch -m mytest
# deletes everything associated with it
vmchamp rm -m mytest
```

In a project folder (e.g. ~/src/myproj):

```bash
# starts the myproj machine and connects to it
vmchamp start
# change settings
vmchamp setup
# you can use ssh too
ssh myproj.vmchamp
# stop and free all memory
vmchamp stop
```

## Docs

See the [guide](guide/README.md).

## Old version

The old C# version (up to v0.0.7) is in [`legacy/`](legacy/).
