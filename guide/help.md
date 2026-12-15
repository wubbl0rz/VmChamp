# vmchamp help

Show the vmchamp overview, or the whole guide.

## Usage

```text
Usage: vmchamp help [--guide]

Show the vmchamp overview, or the whole guide.

Options:
  --guide     the whole guide in a pager, with contents
  -h, --help  show this help

Examples:
  vmchamp help
  vmchamp help --guide
```

`vmchamp help` (or `vmchamp --help`) prints the overview: every command with
one line, the global options and where the guide is.

`vmchamp help --guide` shows the whole guide in a pager: a contents list, then
every page of [this guide](README.md). On Linux they are shown as man pages
with `man -l`; elsewhere, or without `man`, as Markdown through `PAGER` or
`less`.

A command's own help is its `--help`: `vmchamp start --help`, `vmchamp filter
add --help`. `vmchamp help` takes no command.
