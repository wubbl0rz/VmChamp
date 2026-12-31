# vmchamp status

Show the machine, its settings and its problems.

## Usage

```text
Usage: vmchamp status [options]

Show the state, settings and problems of the machine, with fixes. Read-only.
Exit 1 if a check fails.

Options:
  --verbose               also show empty settings and where the files are
  --ssh-config            print the ssh config entry of the running machine
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp status
  vmchamp status -m myapp
  vmchamp status --ssh-config
```

status shows the machine state (running, stopped, none, or what halts it) and whether it is
outdated, its settings and ssh command, what it uses while running, its image's
Linux and age, and its network rules or isolation. `disk` is what the machine
takes on the host: a vm its own layer on the shared base disk (of its size), a
container its writable layer, then its home on the host (`· home 840 MiB`).
`kernel` shows when a vm has a [newer kernel](start.md#kernel-updates-in-a-vm)
for its next start.
Then each problem of the machine, or of the host for it, with a fix: `/dev/kvm` and the virtiofsd
sandbox on vm (Hypervisor.framework on a Mac), the engine on container, free disk space on both.

- `--verbose` adds settings without a value and where the project files are.
- `--ssh-config` prints only the ssh entry of the running machine.
- In a folder with no settings and no machine it says only that, with one
  hint:

  ```text
  myapp  no machine yet

  hint: vmchamp setup, or vmchamp start
  ```

  `--verbose` then lists only the files there are; those of the project
  itself are made at its first start.
- Asks for network rules from the machine show as one warning (`the
  machine asks for a rule: …`, or `3 asks open: …`), with `vmchamp filter`
  to decide them. A login in `auth` that is missing on the host
  warns too (`claude: no login yet: vmchamp auth claude login`; the
  same for `codex`).
- It changes nothing and exits 1 if something fails.

For the whole host use [`vmchamp self status`](self.md); for JSON
[`vmchamp unattended status`](unattended.md); in the machine `vmchamp-info`.
