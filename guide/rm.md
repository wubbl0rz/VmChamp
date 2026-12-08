# vmchamp rm

Remove the machine and what vmchamp keeps of the project.

## Usage

```text
Usage: vmchamp rm [options] [NAME | DIR]...

Remove the machine, settings, network rules, home, logs and ssh entry.
Ask first. The shared image stays.

Options:
  --all        remove every project that has no machine left
  --leftovers  remove only what is left of projects that are gone
  --force      do not pull a cloned project's work first
  -y, --yes    do not ask
  -h, --help   show this help

Examples:
  vmchamp rm
  vmchamp rm myapp ~/src/old
  vmchamp rm --leftovers
```

### What goes

The machine, its settings and network rules, its home on the host, its logs and
its ssh entry. The base image stays: other projects share it. With several
names, rm first checks them all; if one is unknown, it removes nothing.

### When it asks

rm asks when there is a machine or a home, when the name is not the current
directory's project, and for scratch machines. Everything in the machine
outside `/work` is lost; for a scratch machine, everything.

Without a terminal it cannot ask: then the home stays and rm refuses the rest.
`--yes` answers yes: all of it goes, the home too. Not with `--all` or
`--leftovers`.

### --all

Removes every project and scratch machine that has no machine. It asks once for
projects whose directory still exists or only looks gone. If no machine is left
at all, it also removes the shared builder VMs, base images, base disks and
downloads, and says how much space each took.

### --leftovers

Removes, without asking, what is left of gone projects: homes, settings, logs,
ssh entries, and files older vmchamps left in `~/.cache/vmchamp`. A project is
gone when its directory is gone, or it has neither a machine nor settings. A
directory on an unmounted or encrypted mount only looks gone: rm asks then, and
keeps it without a terminal.

### Cloned projects

Before a cloned project's home goes, rm pulls its work as `vmchamp pull` does.
If it cannot pull, it removes nothing. `--all` and `--leftovers` keep the home
of a cloned project that has no machine. `--force` removes without pulling.
