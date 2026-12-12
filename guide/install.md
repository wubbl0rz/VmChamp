# Install

vmchamp is one static binary for Linux on x86-64. Install it as the
binary, or as a package from the apt or dnf repo or the AUR.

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

## The repos' key

The apt and dnf repos are signed with the key
`E0A7 1317 3B13 2B2A A0EE 6D32 5EF1 CA5F B28F 6009`; dnf shows it when
it imports the key. Check it before the installation:

```bash
curl -fsSL https://wubbl0rz.github.io/VmChamp/vmchamp.asc | gpg --show-keys
```

With a package, updates come with your package manager, and the guide's
pages are man pages: `man vmchamp`, `man vmchamp-start`, …
