# vmchamp rm

Remove the machine and what vmchamp keeps of the project.

## Usage

```text
Usage: vmchamp rm [options]

Remove the machine, settings, network rules, home, logs and ssh entry.
Forget ssh keys only it had. Ask first. The shared image stays.

Options:
  --all                   remove every project that has no machine left
  --leftovers             remove only what is left of projects that are gone
  --force                 do not pull the work of a cloned project first
  -y, --yes               do not ask
  -m, --machine NAME|DIR  a machine, not the one of this directory; repeatable
  -h, --help              show this help

Examples:
  vmchamp rm
  vmchamp rm -m myapp -m ~/src/old
  vmchamp rm --leftovers
```

### What goes

The machine, its settings, custom setup and network rules, its home on the
host, its logs and its ssh entry. The ssh keys of `vmchamp auth ssh add`
that no other machine has are forgotten and leave the vmchamp ssh agent (the
key files stay; `--all` and `--leftovers` do so too). Directories opened
with `vmchamp mounts open` are closed first. The base image stays: other
projects share it. With several names, rm first checks them all; if one is
unknown, it removes nothing.

A running vm is not shut down first: it writes out what it holds for `/work` and
the mounts, then ends at once. Programs in it get no chance to save.

### When it asks

rm asks when there is a machine or a home, when the name is not the project
of the current directory, and for scratch machines. Everything in the machine
outside `/work` is lost; for a scratch machine, everything.

Without a terminal it cannot ask: rm then fails and names `--yes`. `--yes`
answers yes: all of it goes, the home too. `--all` and `--leftovers` take it
too.

### --all

Removes every project and scratch machine that has no machine. It asks once for
projects whose directory still exists or only looks gone (without a terminal it
fails unless `--yes`). Only projects and scratch machines: the login machine
of `vmchamp auth` (`vmchamp-auth`, with its home), the builder vm, base disks
and base images stay. `vmchamp self status --verbose` shows them; `vmchamp
self repair` removes the login machine and the builder vm, `vmchamp self
uninstall` all of it.

### --leftovers

Removes, without asking, what is left of gone projects: homes, settings, logs,
ssh entries, and files older vmchamps left in `~/.cache/vmchamp`. A project is
gone when its directory is gone, or it has neither a machine nor settings. A
directory on an unmounted or encrypted mount only looks gone: rm asks then, and
fails without a terminal, unless `--yes`.

### Cloned projects

Before the home of a cloned project goes, rm pulls its work as `vmchamp pull`
does. If it cannot pull, it removes nothing. `--all` and `--leftovers` keep the
home of a cloned project that has no machine. `--force` removes without pulling.
