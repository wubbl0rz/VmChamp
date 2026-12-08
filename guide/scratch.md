# vmchamp scratch

Start a scratch machine without a project and connect.

## Usage

```text
Usage: vmchamp scratch [options] [NAME]

Start a scratch machine and connect with ssh, in its home. It has
no project and no /work, and stays until vmchamp rm.

Options:
  --recreate  rebuild the machine on the newest base; keep the home
  --verbose   show the full build output
  -h, --help  show this help

Examples:
  vmchamp scratch
  vmchamp scratch try
```

A scratch machine has no project directory and no `/work`: ssh lands in its
home. Its home, settings and network rules live on the host, like a project's.
Other commands take its name: `vmchamp stop try`, `vmchamp setup try`,
`vmchamp network internet try`. List them with `vmchamp ls --scratch`.

- Without a name, scratch makes one: `scratch-` and 4 hex digits. A name is
  lowercase letters, digits, `-` and `_`, at most 32.
- A new one runs setup first, proposing the smallest size (2 CPUs, 4 GiB).
  Without a terminal it fails.
- It stays until you remove it: `vmchamp rm NAME` deletes the machine, its home,
  settings and rules after asking.
