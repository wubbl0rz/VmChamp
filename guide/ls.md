# vmchamp ls

List all machines.

## Usage

```text
Usage: vmchamp ls [--scratch]

List all machines: name (ssh NAME.vmchamp), state, disk and project directory.

Options:
  --scratch   list only the scratch machines
  -h, --help  show this help

Examples:
  vmchamp ls
  vmchamp ls --scratch
```

Each line has the machine name (its ssh host is NAME.vmchamp; in a setup
under `VMCHAMP_DIR` NAME.ID.vmchamp, see [start](start.md)), its state and
its project directory, or `scratch`. A running machine also shows its CPU and
memory use. `disk` is what the machine itself takes on the host, stopped
ones too: a vm its own layer on the shared base disk, a container its
writable layer. The shared base disks and images are not counted (`vmchamp
self status` shows them), nor the home (`vmchamp status` shows it). A
machine of a project you cannot read is marked as another user's. Below the list, a note per machine that waits for your decision on network rules
(`myapp: 3 asks open for network rules`, decided in `vmchamp filter -m
myapp`).

The login machine of `vmchamp auth` (`vmchamp-auth`) belongs to vmchamp and is
not listed: `vmchamp auth` and `vmchamp self status --verbose` show it. Nor is
the builder vm `vmchamp-builder` (`vmchamp self status`).

ls covers every engine vmchamp knows: the host's Docker and rootless Podman
sockets, `DOCKER_HOST`, and engines recorded in project settings. It changes
nothing. `ps` and `list` are other names for ls. For JSON use
[`vmchamp unattended ls`](unattended.md).
