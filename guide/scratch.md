# vmchamp scratch

Start a scratch machine without a project and connect.

## Usage

```text
Usage: vmchamp scratch [options] [KEY=VALUE...] [-- COMMAND [ARG...]]

Start a scratch machine (no /work; until vmchamp rm) and ssh into its home,
or run COMMAND there. A new one takes the KEY=VALUE of setup as settings.

Options:
  -d, --detach        start it, no ssh session (needed without a terminal)
  -t, --tty           with -- COMMAND: give it a terminal (an editor, top)
  -y, --yes           do not ask; a new machine takes the proposed settings
  --from NAME         a new machine takes the settings of template NAME
  --no                answer no to each question: keep the machine as it is
  --recreate          rebuild the machine on the newest base; keep the home
  --desktop           show its desktop too (feature desktop or desktop-gpu)
  --no-viewer         with --desktop: only forward it, until Ctrl+C
  --verbose           show the full build output
  -m, --machine NAME  the scratch machine NAME, else a new one
  -h, --help          show this help

Examples:
  vmchamp scratch
  vmchamp scratch -m try -- uname -a
  vmchamp scratch -m try -d network=internet distro=fedora
```

A scratch machine has no project directory and no `/work`: ssh lands in its
home. Its home, settings and network rules live on the host, like those of a
project. Other commands take its name with `-m`: `vmchamp stop -m try`,
`vmchamp setup -m try network=internet`. List them with `vmchamp ls --scratch`.

- Without a name, scratch makes one: `scratch-` and 4 hex digits. A name is
  lowercase letters, digits, `-` and `_`, at most 32.
- A new one runs setup first, proposing the smallest size (2 CPUs, 4 GiB).
  `KEY=VALUE` (the [keys](setup.md#keyvalue) of setup) gives its settings without
  the form and takes the proposal for the rest; `--yes` alone takes the
  whole proposal:
  `vmchamp scratch -m try -d network=internet distro=fedora`. Without a
  terminal one of the two is needed. Later `vmchamp setup -m try KEY=VALUE`
  changes them; scratch refuses `KEY=VALUE` then. `--from NAME` starts from a
  [template](setup.md#templates).
- Without a terminal, scratch needs `--detach` (no ssh session) or a command,
  and `--yes` where it would ask, as [start](start.md) does.
- `vmchamp scratch -m try -- uname -a` runs a command in its home instead of
  the shell and exits with its code, as [start](start.md#run-a-command) does. `--no` answers no to each
  question instead and keeps the machine as it is.
- `--desktop` and `--no-viewer` open its desktop as
  [start](start.md#the-desktop) does: `vmchamp features add -m try desktop`
  first.
- It stays until you remove it: `vmchamp rm -m NAME` deletes the machine, its home,
  settings and rules after asking.
