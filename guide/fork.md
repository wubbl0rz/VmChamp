# vmchamp fork (experimental)

Copy the project to another host over ssh.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp fork [options] [USER@]HOST:DIR

EXPERIMENTAL: copy the project with its home, settings and rules to
another host over ssh. Ask first; the project here stays.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --no-dir                do not send the directory; it is on the target already
  --vmchamp PATH          run vmchamp at PATH on the target
  -y, --yes               do not ask
  -h, --help              show this help

Examples:
  vmchamp fork -m myapp me@desktop:~/src/myapp
  vmchamp fork --no-dir -m ~/src/app desktop:src/app
```

### What goes

The project directory, its home on the host (whole, including ssh keys, tokens
and shell history), settings, custom setup, network rules, and the global
groups and own
features they use. Not the machine (`vmchamp start` on the target builds a new
one), the blocked record or logs.

The logins of Claude Code and Codex in the home (`~/.claude/.credentials.json`,
`~/.codex/auth.json`) stay here: two machines with one login log each other
out when the tool renews it. Set them up on the target once (`vmchamp auth`
there, or log in in the machine).

Mounts and USB devices (settings `mounts` and `devices`) stay here: they are
this host's paths and devices. Set them up on the target again
(`vmchamp mounts add`, `vmchamp setup devices=...`). Global mounts and open
sshfs mounts (`vmchamp mounts open`) do not go either. The ssh agent (`auth = ssh` with
its `ssh_keys`) and clipboard settings go and use the
target's: keys of `vmchamp auth ssh` must be added there again.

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
