# vmchamp fork (experimental)

Copy a project to another host over ssh, or into a file: export it with
`--out`, import it with `--from`.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp fork [-m NAME|DIR] [--no-dir] [options] [USER@]HOST:DIR
       vmchamp fork [-m NAME|DIR] [--no-dir] --out FILE
       vmchamp fork [--yes] --from FILE [DIR]

EXPERIMENTAL: copy a project with its home, settings and rules to another
host over ssh, or export it to a file (--out) and import that (--from).

Options:
  --from FILE             set up the project of FILE here
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --no-dir                leave the directory out; the target must have it already
  --out FILE              write to FILE (new, or a directory), not to a host
  --vmchamp PATH          run vmchamp at PATH on the target
  -y, --yes               do not ask
  -h, --help              show this help

Examples:
  vmchamp fork -m myapp me@desktop:~/src/myapp
  vmchamp fork -m myapp --out /mnt/usb/myapp.vmchamp
  vmchamp fork --from /mnt/usb/myapp.vmchamp ~/src/myapp
```

The three forms:

- `vmchamp fork HOST:DIR`: to a host that runs vmchamp, over ssh.
- `vmchamp fork --out FILE` (export): into a file, for a host that is not
  there yet, or as a backup.
- `vmchamp fork --from FILE [DIR]` (import): set up the project of such a file
  on this host.

The project here stays in all three; remove it with `vmchamp rm`. Nothing
syncs back.

### What goes

The project directory, its home on the host (whole, including ssh keys, tokens
and shell history), settings, custom setup, network rules, and the global
groups and own features they use.

Not the machine and its system disk: the next `vmchamp start` builds a new
one. What you installed in the machine by hand, outside features and custom
setup, and Docker's data do not go, nor do the blocked record and logs.

The logins of Claude Code and Codex in the home (`~/.claude/.credentials.json`,
`~/.codex/auth.json`) stay here: two machines with one login log each other
out when the tool renews it. Set them up on the target once (`vmchamp auth`
there, or log in in the machine). A file kept as a backup is without them too.

Mounts and USB devices (settings `mounts` and `devices`) stay here: they are
this host's paths and devices. Set them up on the target again
(`vmchamp mounts add`, `vmchamp setup devices=...`). Global mounts and open
sshfs mounts (`vmchamp mounts open`) do not go either. The clipboard setting
goes and uses the target's. The ssh agent (`auth = ssh` with its `ssh_keys`)
goes over ssh, but keys of `vmchamp auth ssh` must be added there again; from
a file it is left out (below).

A running machine is refused: stop it first. The login machine of
`vmchamp auth` cannot be forked.

### To a host

The target directory is written as scp takes it: `~/src/app` and `src/app` are
in the ssh user's home. It must not exist. With `--no-dir` it must exist
already (e.g. a git clone) and only the rest goes. A scratch machine has no
directory: write `host:`.

fork shows what goes and asks. The target changes nothing if it already has the
project or its machine name, has a group or feature of the same name with other
content, cannot read the rules or features, lacks room, or runs another fork
version. Use `--vmchamp` if vmchamp is not on the `PATH` of ssh commands there.

fork uses `~/.local/bin/vmchamp` if present. Else, on the same OS and
architecture, it offers to install this vmchamp there (default no; `--yes`
says yes). An existing file is never replaced.

One ssh connection runs `vmchamp internal fork-receive` on the target. The
target puts parts in place only when all arrived; a cut connection leaves it as
it was, so run fork again. Files belong to the target's user.

### Into a file: --out

> [!WARNING]
> The file is not encrypted. It holds the home: ssh keys, tokens (`gh`, `npm`,
> cloud tools) and shell history.

The file is made with mode 0600: only you can read it here. A USB stick with
FAT or exFAT keeps no modes; fork says so. To encrypt it, use a tool of your
own, such as `gpg -c FILE`, and delete the plain file.

If FILE is a directory, the file in it is `NAME-DATE.vmchamp`. A file is never
replaced, and it cannot go into the project directory or the home: the machine
reads and writes there. `--no-dir` leaves the project directory out. fork
does not ask here.

The format is what goes over ssh, compressed with zstd, with a sha256 at the
end. Both hosts need vmchamp with the same fork version.

### Out of a file: --from

fork checks the file, shows what comes in and asks (`--yes`: do not ask).

The project directory goes to DIR, which must not exist yet; without DIR it
gets the name of the machine, in the current directory. A file made with
`--no-dir` is without it: put the directory there first and name it as DIR. A
scratch machine takes no DIR.

A file that was cut off or changed is refused before anything is written.
Nothing changes either for the reasons a target host refuses (above), or if
DIR is where no project may be (in another project, `~/.ssh`, your whole home).

Take only files you trust. The sum finds damage, not a forged file: whoever
makes a file chooses what is in it. The question shows it: network mode and
rules, GPU, custom setup and features (they run as root in the machine), and a
global group that takes the place of one of vmchamp. Programs in the home and
the project can do all the machine may.

Never taken from a file:

- mounts and USB devices of this host;
- logins of this host (`auth`, `ssh_keys`): give them to the machine again
  with `vmchamp auth add`;
- setuid bits, devices, and files outside the project directory and home.

Hooks and settings in `.git` that make git on the host run programs come with
the project directory. fork names them: look at them before you use git there.
