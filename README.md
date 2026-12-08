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

```bash
mkdir -p ~/.local/bin
curl -fL -o ~/.local/bin/vmchamp \
  https://github.com/wubbl0rz/VmChamp/releases/latest/download/vmchamp-linux-amd64
chmod +x ~/.local/bin/vmchamp
```

If `vmchamp` is not found, add `~/.local/bin` to your `PATH`.

Shell completion (bash, zsh, fish): `vmchamp completion --install`.

Later updates (with signature check): `vmchamp self upgrade`.

You can verify the release with minisign2 if you want. `SHA256SUMS` is signed (`SHA256SUMS.minisig2`) with this key:
`U0xfGBbPLWwyTZZ/LSDnvTdr/rksLI3FM5+oNnsp67AfGdtZ8vcFVp7n`

## Old version

The old C# version (up to v0.0.7) is in [`legacy/`](legacy/).
