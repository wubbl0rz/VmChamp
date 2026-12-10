# vmchamp mounts

Give machines more host directories: a dotfiles repo, a directory of skills or
notes. Read-only unless you say otherwise.

## Usage

```text
Usage: vmchamp mounts [-m NAME|DIR | --global]
       vmchamp mounts COMMAND [options] DIR...

List the host dirs the machine sees beside /work and its home: live,
read-only unless rw, each under /vmchamp/host at its host path
(~/dotfiles: /vmchamp/host/home/you/dotfiles). --global: every machine's.

Commands:
  add  mount host dirs in the machine, read-only unless --rw
  rm   take dirs off the mounts

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  --global                every machine's mounts, not the project's
  -h, --help              show this help

Examples:
  vmchamp mounts add ~/dotfiles
  vmchamp mounts add --global ~/ai/skills
```

### How it works

- A machine sees `/work` (the project) and its own home. `vmchamp mounts add
  DIR` gives the project's machine one more host directory; `--global` gives
  it to every machine (`mounts` in vmchamp's config, [self](self.md)). A path
  in both counts once, as the project has it.
- **Live:** the machine sees the directory as it is on the host. A change on
  the host shows at once, nothing is copied.
- **Read-only** unless added with `--rw`. The host refuses the writes, not the
  machine: in a vm virtiofsd serves the share read-only, a container gets a
  read-only bind mount. Root in the machine cannot write either, nor remount it.
- **Where:** every mount lands under `/vmchamp/host`, at its path on the host
  (`~/dotfiles` → `/vmchamp/host/home/<you>/dotfiles`, `/srv/data` →
  `/vmchamp/host/srv/data`), apart from the machine's own directories.
  Nothing is mounted into the machine's home. `vmchamp-info` in the machine
  lists them; a link in the machine makes one handy
  (`ln -s /vmchamp/host/home/<you>/dotfiles ~/dotfiles`).
- **Directories only.** For a single file, mount the directory it is in and
  link to the file in the machine. A bind of one file would miss every save
  of an editor that writes a new file and renames it; a vm cannot share
  one at all. For a token there is `vmchamp-secret`.
- **One in another:** a rw directory in a read-only one is fine
  (`~/dotfiles` read-only, `~/dotfiles/cache` rw); the outer one is mounted
  first. Refused are the same mode twice (it is there already) and a
  read-only one in a rw one: root in a vm could unmount it and write it
  through the outer one.
- **When:** the next start applies a change. A vm takes it as it is; a
  container is replaced, since its mounts are fixed when it is made (its home
  and `/work` stay). A running machine keeps its mounts until it stops;
  `vmchamp start` says so.
- `vmchamp setup` shows the mounts on its form; `vmchamp setup mounts=…` sets
  the project's list at once (`~/a,~/b:rw`).
- A directory that is missing at start is an error that names it: make it, or
  `vmchamp mounts rm` it.

### Keys and tokens: a warning

Some directories hold what a machine, and an agent in it, should not read.
`vmchamp mounts add` warns of them and asks (`--yes` answers it without a
terminal); you decide:

- `/`, your home, and any directory that holds your home;
- `~/.ssh`, `~/.gnupg`, `~/.minisign`, what lies in them, what holds them;
- `~/.claude` and `~/.config` as a whole (credentials, hooks, every program's
  settings); a directory in them, such as `~/.claude/skills` or
  `~/.config/nvim`, is fine;
- vmchamp's own directories (config, cache, data: the machines' disks and
  homes, the root key), what lies in them, what holds them.

Each is checked by the path you give and by its real path, all symlinks
followed: `~/stuff -> ~/.ssh` warns as `~/.ssh` does. A link like that is
also warned of at every start, since it may have changed since. `vmchamp
mounts` shows the warning beside the mount.

Refused is only what cannot work: the project directory or one in it (it is
`/work` already), a file, and the mounts one in another above. A mount is
made of the real path vmchamp found, opened without following a symlink.

### rw: think twice

`--rw` warns and asks first (`--yes` answers it without a terminal). With it:

- the machine may change every file there, and the host sees the change at
  once. Files the host runs later may then be the machine's: a `.bashrc` in
  dotfiles, a skill or hook an agent on the host follows, a repo's
  `.git/hooks` and `.git/config` (git on the host runs them; see
  [start](start.md) on git and [setup](setup.md) on `clone`);
- several machines that write the same directory get in each other's way.

A read-only mount has neither problem: the machine can only read it.


## vmchamp mounts add

```text
Usage: vmchamp mounts add [-m NAME|DIR | --global] [--rw [--yes]] DIR...

Mount host dirs in the project's machine (--global: in every machine),
read-only: root in the machine cannot write either. --rw lets it write,
after a warning; so does a dir with keys or tokens (~/.ssh). The next
start applies it: a vm takes it, a container is replaced (/work and the
home stay).

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  --global                every machine (vmchamp's config)
  --rw                    the machine may write in it (asks first)
  -y, --yes               do not ask (--rw, keys or tokens)
  -h, --help              show this help

Examples:
  vmchamp mounts add ~/dotfiles ~/notes
  vmchamp mounts add --rw ~/ai/scratch
```

## vmchamp mounts rm

```text
Usage: vmchamp mounts rm [-m NAME|DIR | --global] DIR...

Take dirs off the mounts. The next start applies it.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  --global                every machine's (vmchamp's config)
  -h, --help              show this help

Examples:
  vmchamp mounts rm ~/notes ~/dotfiles
```
