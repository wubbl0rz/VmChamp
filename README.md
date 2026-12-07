<div align="center" width="100%">
    <img src="assets/logo.png" width="150" />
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
    <img src="assets/demo.gif" alt="vmchamp demo: vmchamp start in a project dir, ready in under a second, inside the machine with the project in /work" width="100%" />
</p>

## Prerequisites

- Linux on x86-64
- For VMs (the default): virtualization turned on in the BIOS/UEFI
  (Intel VT-x or AMD-V), and your user in the group `kvm`:
  ```bash
  sudo usermod -aG kvm $USER   # then log out and in again
  ```
- Or for containers instead of VMs: Docker (your user in the group
  `docker`) or rootless Podman

`vmchamp setup` checks all of this and tells you what is missing.

## Install

```bash
mkdir -p ~/.local/bin
curl -fL -o ~/.local/bin/vmchamp \
  https://github.com/wubbl0rz/VmChamp/releases/latest/download/vmchamp-linux-amd64
chmod +x ~/.local/bin/vmchamp
vmchamp --version
```

If `vmchamp` is not found, add `~/.local/bin` to your `PATH`.

To check the download against the release's checksums:

```bash
cd ~/.local/bin
curl -fsSL https://github.com/wubbl0rz/VmChamp/releases/latest/download/SHA256SUMS \
  | sed 's/vmchamp-linux-amd64$/vmchamp/' | sha256sum --check --ignore-missing
```

Later updates: `vmchamp self upgrade` (it checks the release's signature).

## First steps

```bash
vmchamp setup     # once: choose VM or container, Linux, size, network
cd ~/my-project
vmchamp start     # builds the machine on the first start, then you are in it
```

Inside the machine your project is in `/work`. Leave with `exit`; the
machine keeps running, and `ssh <name>` gets you back in from the host
(the name `setup` gave it).

```bash
vmchamp ls        # your machines
vmchamp stop      # stop this project's machine
vmchamp rm        # remove it (the project's files stay)
vmchamp help      # everything else, e.g. vmchamp help network
```

## Old version

The old C# version (up to v0.0.7) is in [`legacy/`](legacy/).
