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

## Usage

The first start takes a few minutes because it builds the image once.

Quickly start a test machine from anywhere:

```bash
# starts a throwaway machine for testing and connects to it
vmchamp scratch mytest
# deletes everything associated with it
vmchamp rm mytest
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
