# vmchamp fork (experimental)

Copy the project to another host over ssh.

> [!CAUTION]
> Experimental: it works, but rough edges remain; please report problems.

## Usage

```text
Usage: vmchamp fork [options] (NAME | DIR) [USER@]HOST:DIR

EXPERIMENTAL: copy the project to another host over ssh: directory,
home, settings, rules and the groups and features they use. Ask first; this
copy stays.

Options:
  --no-dir        do not send the directory; it is on the target already
  --vmchamp PATH  run vmchamp at PATH on the target
  -y, --yes       do not ask
  -h, --help      show this help

Examples:
  vmchamp fork myapp me@desktop:~/src/myapp
  vmchamp fork --no-dir ~/src/app desktop:src/app
```

### What goes

The project directory, its home on the host (whole, including ssh keys, tokens
and shell history), settings, network rules, and the global groups and own
features they use. Not the machine (`vmchamp start` on the target builds a new
one), timed rules, the blocked record or logs.

The target directory is written as scp takes it: `~/src/app` and `src/app` are
in the ssh user's home. It must not exist. With `--no-dir` it must exist
already (e.g. a git clone) and only the rest goes. A scratch machine has no
directory: write `host:`.

### Checks

fork shows what goes and asks. A running machine is refused: stop it first.
The target changes nothing if it already has the project or its machine name,
has a group or feature of the same name with other content, cannot read the
rules or features, lacks room, or runs another fork version. Use `--vmchamp`
if vmchamp is not on the `PATH` of ssh commands there.

### No vmchamp on the target

fork uses `~/.local/bin/vmchamp` if present. Else, on the same OS and
architecture, it offers to install this vmchamp there (default no; `--yes`
says yes). An existing file is never replaced.

### How it goes

One ssh connection runs `vmchamp internal fork-receive` on the target. The
target puts parts in place only when all arrived; a cut connection leaves it as
it was, so run fork again. Files belong to the target's user. The project here
stays; remove it with `vmchamp rm`. Nothing syncs back.
