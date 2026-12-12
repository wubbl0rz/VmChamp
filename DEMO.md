# vmchamp demo

vmchamp gives every project its own sandboxed Linux machine: a VM or a
container, one command away, with your project in `/work`. Here are
thirteen things it can do.

![vmchamp in 15 seconds: one command and you're in, the network under your control, a desktop in the machine, your app on your host](https://raw.githubusercontent.com/wubbl0rz/assets/master/vmchamp/demo/demo-teaser.gif)

[1 Start](#1-one-command-and-youre-in) · [2 Setup](#2-a-vm-or-a-container-any-linux) · [3 Network](#3-network-under-your-control) · [4 Ports](#4-your-dev-server-on-your-host) · [5 Features](#5-docker-mise-nix-one-keypress-each) · [6 Folders](#6-folders-between-host-and-machine) · [7 USB](#7-usb-devices) · [8 Desktop](#8-a-desktop-in-the-machine) · [9 Scratch](#9-scratch-machines-try-anything-throw-it-away) · [10 Overview](#10-all-your-machines-at-a-glance) · [11 Editor](#11-your-editor-on-the-host) · [12 Claude inside](#12-claude-in-the-machine) · [13 Claude on the host](#13-claude-on-the-host-machines-as-tools)

## 1. One command and you're in

```bash
cd ~/src/webshop
vmchamp start
```

The first start asks a few questions and builds the machine; every
start after that connects in under a second. Your project is `/work`
in the machine, with its git history; what you change there is changed
on your host.

https://github.com/user-attachments/assets/c3901372-8184-471a-bf6a-23853ea1f76d

## 2. A VM or a container, any Linux

```bash
vmchamp setup
```

One form for everything: the backend (a **VM** with its own kernel, or a
**container** on Docker or rootless Podman), the Linux (Debian, Ubuntu,
Fedora, RHEL, Arch), the size, the network, features. Arrow keys
change a value, `Save and start` starts it. Without the form:
`vmchamp setup backend=container distro=fedora`.

https://github.com/user-attachments/assets/ee055c22-2b3b-450f-bdd1-3a1296b5e84c

## 3. Network under your control

```bash
vmchamp setup network=filtered     # only what your rules allow
vmchamp filter                     # what was blocked: Enter allows it
```

Four modes: `closed` (no network), `filtered` (only what your rules
allow), `internet` (the default: internet, but not your LAN or host) and
`all`. The prompt in the machine has the mode's colour. In `filtered`,
`vmchamp filter` lists what got blocked, live: Enter allows it, Ctrl+S
saves. `network=internet-until-stop` opens up until the next stop.

https://github.com/user-attachments/assets/022de141-e040-417c-a4fc-bbfe95ca12a8

## 4. Your dev server, on your host

```bash
vmchamp-forward 8000               # in the machine
curl localhost:8000                # on the host
```

The app runs in the sandbox; `vmchamp-forward` puts one port of it on
your host's localhost (`hostport:port` for another port on the host).
`vmchamp-forward --help` names the usual ports' services.

https://github.com/user-attachments/assets/33ba8661-1e24-4d7f-9c24-fc55af53af56

## 5. Docker, mise, Nix: one keypress each

```bash
vmchamp setup                      # line "features …": space turns one on
vmchamp features add docker mise
```

Features install software into the machine: `docker`, `podman`, `mise`
(node, python, go, …), `nix` (with devbox), `build`, `chrome`. They are
built once into a cached layer, so every project with the same set
starts from it. Write your own with `vmchamp features new`.

https://github.com/user-attachments/assets/995451db-5430-4052-ae15-da511fc06d39

## 6. Folders between host and machine

```bash
vmchamp mounts add ~/dotfiles              # a host folder in the machine, read-only, live
vmchamp mounts open build ~/mnt/build      # the machine's ~/build on the host (sshfs)
vmchamp mounts                             # both directions
```

Besides `/work`, a machine sees only the host folders you add, under
`/vmchamp/host/…`, read-only unless you say `--rw` (it warns before
`~/.ssh` or your whole home). The other way round, `mounts open` puts a
folder of the machine on your host, for your editor or file manager.

https://github.com/user-attachments/assets/96244d37-2f94-4f03-bf2e-8ff8945b91d0

## 7. USB devices

```bash
vmchamp setup                              # line "devices …": type to search, space picks
vmchamp setup devices=0fcf:1009:A1B2       # without the form (vendor:product:serial)
```

Give a machine a USB stick, a board or a phone. Unplug it and plug it
in again: the machine gets it back (VM, container on Docker). A device
that belongs to root: setup asks to give it to you, with a udev rule in a
file of vmchamp's own, taken back when no project uses it. In the
machine: `lsusb`.

https://github.com/user-attachments/assets/6b06dc5b-f40d-44a5-8640-9a255682e062

## 8. A desktop in the machine

```bash
vmchamp features add desktop
vmchamp start --desktop
```

A window on your host with the machine's own desktop (IceWM): GUI
programs from the machine, no X11 forwarding, nothing to install:
vmchamp brings its own viewer.

https://github.com/user-attachments/assets/2715ce91-b5a1-4fa2-85ec-1f057e5d18d2

## 9. Scratch machines: try anything, throw it away

```bash
vmchamp scratch                    # a machine without a project
vmchamp rm -m try                  # gone
```

A scratch machine has no project and no `/work`: try a package, a
script from the internet, a `sudo rm -rf` – your host stays clean.
`vmchamp rm` removes it with its home.

https://github.com/user-attachments/assets/93a6e3f8-5440-4cdf-a618-b6f724c5a55d

## 10. All your machines at a glance

```bash
vmchamp ls                         # every machine: state, CPU, memory, disk
vmchamp status                     # this project's machine, its settings, its problems
```

One machine per project, each in its own network mode. `vmchamp ls`
shows them all; `vmchamp status` says what a machine has and what is
wrong with it, with the command that fixes it. `vmchamp logs -f --all`
follows the logs of all of them.

![vmchamp ls with VMs and containers, vmchamp status of one](https://raw.githubusercontent.com/wubbl0rz/assets/master/vmchamp/demo/demo-ls.png)

## 11. Your editor on the host

```bash
vmchamp-open main.go               # in the machine
```

`vmchamp-open` opens a file of the machine in the editor on your host
(VS Code, Zed, …) over ssh; you edit, the machine runs it.

https://github.com/user-attachments/assets/6476daf1-2d84-47e3-a0b2-13521b84bafa

## 12. Claude in the machine

```bash
vmchamp setup network=filtered
vmchamp start                      # then: claude
```

Run an agent with every permission inside the machine: the machine is
its sandbox. In `filtered` it asks you for what it needs
(`vmchamp-info filter ask`), you decide in `vmchamp filter`; it can
forward its app and tell you when it is done.

https://github.com/user-attachments/assets/d67dd516-d9a7-41d1-b451-9692980671d2

## 13. Claude on the host, machines as tools

```bash
vmchamp skill                      # teach your agent how to use vmchamp
```

With the vmchamp skill, an agent on your host starts machines for a
job: here it checks whether a project builds on AlmaLinux 10, in a
machine of its own, and removes it afterwards.

https://github.com/user-attachments/assets/6d0274a9-8cfb-47ef-9ba0-9d3973c4d1f5

---

More: one page per command in the [guide](guide/README.md).
