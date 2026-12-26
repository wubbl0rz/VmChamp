# vmchamp export (experimental)

Write the project into a file, for `vmchamp import` on another host.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp export [options]

EXPERIMENTAL: write the project with its home, settings and rules into
one file, for vmchamp import on another host. The file is not encrypted
and holds the ssh keys and tokens of the home. Stop the machine first.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --no-dir                leave the project directory out
  -o, --output FILE       write to FILE, or into that directory
  -h, --help              show this help

Examples:
  vmchamp export
  vmchamp export -m myapp -o /mnt/usb/myapp.vmchamp
  vmchamp export --no-dir -m ~/src/app -o ~/backup/
```

export is `vmchamp fork` into a file: for a host that is not there yet, or as
a backup. [import](import.md) sets the project up again.

### What is in the file

The project directory (not with `--no-dir`), its home on the host, settings,
custom setup, network rules, and the global groups and own features they use.
Not the machine or its system disk: the next `vmchamp start` builds the
machine anew. What you installed in the machine by hand, outside features and
custom setup, and Docker's data are not in it.

Left out, set them up again after the import:

- the logins of Claude Code and Codex (`~/.claude/.credentials.json`,
  `~/.codex/auth.json`): two machines with one login log each other out when
  the tool renews it. An export kept as a backup is without them too;
- mounts and USB devices: they are this host's paths and devices;
- the keys of the vmchamp ssh agent (`vmchamp auth ssh`);
- sockets, fifos and devices in the project directory or home (listed).

### The file

> [!WARNING]
> The file is not encrypted. It holds all else in the home: ssh keys, tokens
> (`gh`, `npm`, cloud tools) and shell history.

It is made with mode 0600: only you can read it here. A USB stick with FAT or
exFAT keeps no modes; export says so. To encrypt it, use a tool of your own,
such as `gpg -c FILE`, and delete the plain file.

Without `-o`, the file is `NAME-DATE.vmchamp` in the current directory, or
beside the project directory if you are in it. `-o` takes a file or a
directory. A file is never replaced, and the file cannot go into the project
directory or the home: the machine reads and writes there.

The machine must be stopped, as its home must not change meanwhile. The login
machine of `vmchamp auth` cannot be exported.

The format is the stream of [fork](fork.md), compressed with zstd, with a
sha256 at the end. Both hosts need vmchamp with the same version of the
format; import says so if not.
