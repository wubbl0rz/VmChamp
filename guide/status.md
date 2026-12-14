# vmchamp status

Show the machine, its settings and its problems.

## Usage

```text
Usage: vmchamp status [options]

Show the machine's state, settings and problems with fixes. Read-only.
Exit 1 if a check fails.

Options:
  --verbose               also show empty settings and where the files are
  --ssh-config            print the running machine's ssh config entry
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp status
  vmchamp status -m myapp
  vmchamp status --ssh-config
```

status shows the machine's state (running, stopped or none) and whether it is
outdated, its settings and ssh command, what it uses while running, its image's
Linux and age, and its network rules or isolation. Then each problem of the
machine, or of the host for it, with a fix: `/dev/kvm` and the virtiofsd
sandbox on vm, the engine on container, free disk space on both.

- `--verbose` adds settings without a value and where the project's files are.
- `--ssh-config` prints only the running machine's ssh entry.
- In a folder with no settings and no machine it says only that, with one
  hint:

  ```text
  myapp  no machine yet

  hint: vmchamp setup, or vmchamp start
  ```

  `--verbose` then lists only the files there are; the project's own are
  made at its first start.
- Asks for network rules from the machine show as one warning (`the
  machine asks for a rule: …`, or `3 asks open: …`), with `vmchamp filter`
  to decide them. A login in `auth` that the host has no shared one for
  warns too (`claude: no shared login yet: vmchamp auth claude login`).
- It changes nothing and exits 1 if something fails.

For the whole host use [`vmchamp self status`](self.md); for JSON
[`vmchamp unattended status`](unattended.md); in the machine `vmchamp-info`.
