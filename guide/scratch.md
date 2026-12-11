# vmchamp scratch

Start a scratch machine without a project and connect.

## Usage

```text
Usage: vmchamp scratch [options]

Start a scratch machine and connect with ssh, in its home. It has
no project and no /work, and stays until vmchamp rm.

Options:
  -d, --detach        start it, no ssh session (needed without a terminal)
  -y, --yes           do not ask
  --no                answer no to each question: keep the machine as it is
  --recreate          rebuild the machine on the newest base; keep the home
  --desktop           open its desktop in a viewer too (feature desktop)
  --no-viewer         with --desktop: only forward it, until Ctrl+C
  --verbose           show the full build output
  -m, --machine NAME  the scratch machine NAME, else a new one
  -h, --help          show this help

Examples:
  vmchamp scratch
  vmchamp scratch -m try
```

A scratch machine has no project directory and no `/work`: ssh lands in its
home. Its home, settings and network rules live on the host, like a project's.
Other commands take its name with `-m`: `vmchamp stop -m try`,
`vmchamp setup -m try network=internet`. List them with `vmchamp ls --scratch`.

- Without a name, scratch makes one: `scratch-` and 4 hex digits. A name is
  lowercase letters, digits, `-` and `_`, at most 32.
- A new one runs setup first, proposing the smallest size (2 CPUs, 4 GiB).
  Without a terminal it fails.
- Without a terminal, scratch needs `--detach` (no ssh session), and `--yes`
  where it would ask, as [start](start.md) does. `--no` answers no to each
  question instead and keeps the machine as it is.
- `--desktop` and `--no-viewer` open its desktop as
  [start](start.md#the-desktop) does: `vmchamp features add -m try desktop`
  first.
- It stays until you remove it: `vmchamp rm -m NAME` deletes the machine, its home,
  settings and rules after asking.
