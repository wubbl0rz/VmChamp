# vmchamp mounts

Give machines more host directories: a dotfiles repo, a directory of skills or
notes. Read-only unless you say otherwise. The other way, `vmchamp mounts open`
shows a directory of a running machine on the host (sshfs; on a Mac NFS).

## Usage

```text
Usage: vmchamp mounts [-m NAME|DIR | --global]
       vmchamp mounts COMMAND [options] ...

List the host dirs in the machine (under /vmchamp/host) and the
machine dirs open on the host.

Commands:
  add    mount host dirs in the machine, read-only unless --rw
  rm     take dirs off the mounts
  open   mount a dir of the machine on the host (sshfs, NFS on a Mac)
  close  unmount a dir that open mounted

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --global                the mounts of every machine, not those of the project
  -h, --help              show this help

Examples:
  vmchamp mounts add ~/dotfiles
  vmchamp mounts open /home/champ/build ~/mnt/build
```

### How it works

- A machine sees `/work` (the project) and its own home. `vmchamp mounts add
  DIR` gives the project machine one more host directory; `--global` gives
  it to every machine (`mounts` in the vmchamp config, [self](self.md)). A
  project needs its settings first (`vmchamp setup`), `--global` does not. A path
  in both counts once, as the project has it.
- **Live:** the machine sees the directory as it is on the host. A change on
  the host shows at once, nothing is copied.
- **Read-only** unless added with `--rw`. The host refuses the writes, not the
  machine: in a vm virtiofsd serves the share read-only, a container gets a
  read-only bind mount. Root in the machine cannot write either, nor remount it.
- **Where:** every mount lands under `/vmchamp/host`, at its path on the host
  (`~/dotfiles` → `/vmchamp/host/home/<you>/dotfiles`, `/srv/data` →
  `/vmchamp/host/srv/data`), apart from the directories of the machine itself.
  Nothing is mounted into the machine home. `vmchamp-info` in the machine
  lists them; a link in the machine makes one handy
  (`ln -s /vmchamp/host/home/<you>/dotfiles ~/dotfiles`).
- **Directories only.** For a single file, mount the directory it is in and
  link to the file in the machine. A bind of one file would miss every save
  of an editor that writes a new file and renames it; a vm cannot share
  one at all.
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
  the project list at once (`~/a,~/b:rw`).
- A directory that is missing at start is an error that names it: make it, or
  `vmchamp mounts rm` it.

### Keys and tokens: a warning

Some directories hold what a machine, and an agent in it, should not read.
`vmchamp mounts add` warns of them and asks (`--yes` answers it without a
terminal); you decide:

- `/`, your home, and any directory that holds your home;
- `~/.ssh`, `~/.gnupg`, `~/.minisign`, credential dirs (`~/.aws`, `~/.azure`,
  `~/.kube`, `~/.docker`, `~/.password-store`, `~/.mozilla`,
  `~/.local/share/keyrings`, `~/.config/gh`, `~/.config/gcloud`), what lies
  in them, what holds them;
- `~/.claude` and `~/.config` as a whole (credentials, hooks, every program's
  settings); a directory in them, such as `~/.claude/skills` or
  `~/.config/nvim`, is fine;
- the directories of vmchamp itself (config, cache, data: the machine disks and
  homes, the root key), what lies in them, what holds them.

Each is checked by the path you give and by its real path, all symlinks
followed: `~/stuff -> ~/.ssh` warns as `~/.ssh` does. A link like that is
also warned of at every start, since it may have changed since. `vmchamp
mounts` shows the warning beside the mount.

Refused is only what cannot work: the project directory or one in it (it is
`/work` already), a file, a path with a space, comma, colon, quote or
backslash, and the mounts one in another above. A mount is
made of the real path vmchamp found, opened without following a symlink.
That real path is recorded when you add the mount (or at its first start):
if it leads elsewhere later (a machine that writes a dir on its way put a
symlink there), start refuses; `vmchamp mounts rm DIR` and `mounts add DIR`
take the new place. `add` warns and asks when a machine writes on the way.

### rw: think twice

`--rw` warns and asks first (`--yes` answers it without a terminal). With it:

- the machine may change every file there, and the host sees the change at
  once. Files the host runs later may then come from the machine: a `.bashrc` in
  dotfiles, a skill or hook an agent on the host follows, a repo's
  `.git/hooks` and `.git/config` (git on the host runs them; see
  [start](start.md) on git and [setup](setup.md) on `clone`);
- several machines that write the same directory get in each other's way.

A read-only mount has neither problem: the machine can only read it.

### A vm on macOS

There the vm's own process serves `/work`, the home and the mounts
(libkrun). macOS's sandbox confines it to those directories, the vm's disks
and its sockets: what breaks out of the vm gets to nothing else of yours.
What is different from Linux:

- **Names:** the Mac's file system usually ignores case. `Readme` and
  `readme` are one file, in `/work`, the home and the mounts. The machine's
  own disk (`/srv`, `/var/tmp`) tells them apart.
- **Owners:** every file is yours on the Mac. Who owns it in the machine is
  kept in its extended attribute `user.containers.override_stat`. The mode is
  the same on both sides, only that you can always read and write on the
  Mac, and that a setuid bit stays in the machine.
- **Moved or replaced:** a directory moved away while the machine runs can
  no longer be changed from it. Move it back, or stop and start.
- **File systems:** the directory must be on one that finds files by their
  number: APFS and HFS+ do. Start refuses others, most network shares among
  them.

## vmchamp mounts add

```text
Usage: vmchamp mounts add [options] DIR...

Mount host dirs in the machine, read-only unless --rw. The next start
applies it; /work and the home stay.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --global                every machine (the vmchamp config)
  --rw                    the machine may write in it (asks first)
  -y, --yes               do not ask (--rw, a sensitive dir)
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
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --global                those of every machine (the vmchamp config)
  -h, --help              show this help

Examples:
  vmchamp mounts rm ~/notes ~/dotfiles
```

## vmchamp mounts open

```text
Usage: vmchamp mounts open [-m NAME|DIR] MACHINE_PATH HOST_DIR

Mount MACHINE_PATH of the running machine at HOST_DIR on the host
(sshfs; NFS on a Mac). HOST_DIR must be empty and outside the project.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp mounts open /home/champ/build ~/mnt/build
  vmchamp mounts open -m api /var/log ~/mnt/api-logs
```

### The other way: a machine dir on the host

`vmchamp mounts open MACHINE_PATH HOST_DIR` mounts a directory of the
running machine on the host, with the host's `sshfs` (install it:
`sshfs` on Debian, Ubuntu, Arch and openSUSE, `fuse-sshfs` on Fedora and
RHEL). Handy to look at the build output or logs of a machine, or a checkout
outside `/work`, with the host's tools.

- **MACHINE_PATH** is absolute in the machine (`/var/log`,
  `/home/champ/build`). A relative one (`build`) is in the machine user's
  home. Tab completion offers the machine user's home and `/work`, and
  when the machine runs the dirs in it (over its ssh entry; it never starts
  the machine and gives up after 2 seconds). The shell turns an unquoted
  `~/x` into the host's home: quote it (`'~/x'`) for the machine user's.
- **HOST_DIR** must be empty, or not there yet: then it is made (its parent
  must exist) and `close` removes it again. A literal `~/…` (as zsh
  completes it) is taken as in your home. Refused: a dir that is a mount
  point already, and one in the project directory, the machine home on
  the host or its mounts (the machine has those, so its files would show
  inside themselves).
- It goes over the vmchamp ssh entry (`-F`, the alias that never forwards
  your ssh agent): the pinned host key of the machine, the vmchamp key, no
  questions.
- `vmchamp mounts` lists the open ones under "from the machine",
  `vmchamp status` has a line `sshfs`. `vmchamp stop` and `vmchamp rm`
  close them first; a mount that is busy (a shell in it, an open file) is
  unmounted lazily, and the output says so.

### The machine serves these files

Whatever the machine, or an agent in it, wants the host to see, the mount
shows. vmchamp mounts it so that the usual traps do not work:

- `transform_symlinks` and `contain_symlinks`: a symlink in the machine
  whose target is absolute or has a `..` (`notes -> /home/you/.bashrc`)
  reads as an error, so none names the host's own file. Where the host's
  sshfs lacks `contain_symlinks`, `open` warns: `transform_symlinks` alone
  makes only links into the mount relative, a link to anywhere else names
  the host's file. Symlinks are not followed by sshfs.
- `nosuid` and `nodev`: a setuid program or a device file in the machine
  does nothing on the host (FUSE mounts of a user have both anyway; vmchamp
  asks for them all the same).
- `noexec`: nothing in the mount runs on the host by itself (`./build.sh`
  is refused; `sh build.sh` still runs it, so read it first).
- `idmap=user`: the machine user's files show as yours.
- `reconnect`, `ServerAliveInterval=15`: a lost connection is noticed
  within a minute, the mount comes back when the machine does. A machine
  that keeps the connection but answers no file request hangs what touches
  the mount; `vmchamp mounts close` (or `fusermount3 -uz HOST_DIR`) ends it.

What stays: the files come from the machine. `noexec` stops a hook file git
would run, but not an interpreter (`sh build.sh`), nor commands a repo's
`.git/config` names (`core.fsmonitor`, `core.pager`, `!` aliases), an
`.envrc` or an editor's tasks: read them before you use them there. Git in
the mount runs the repo config as you, and so does a git-aware prompt the
moment you `cd` there: use `git -c core.fsmonitor=false -c
core.hooksPath=/dev/null` there, or no git (`open` says so too). Without
`contain_symlinks` a relative symlink can still lead out of the mount
(`../../..`); copy with `cp -P` or `rsync -l`, not by following links.

### On a Mac

A Mac has no sshfs without macFUSE (a kernel extension or a System
Settings switch). So vmchamp uses the NFS client macOS has built in: it
serves the machine dir itself on `127.0.0.1` (the files come over the same
ssh entry as above, with SFTP) and mounts it with `mount_nfs`, as you, no
sudo. The server is a small vmchamp process per mount; it ends when the
mount is closed, and unmounts it when the machine goes.

- macOS asks each app once before it reads a network volume: allow the
  terminal or editor when the dialog comes. Over ssh there is no dialog:
  turn on System Settings → General → Sharing → Remote Login → Allow full
  disk access for remote users.
- Other users of the Mac cannot use the server: it answers one mount
  request, its own, and only calls of your user id. File handles are
  random. Symlinks that leave the machine dir read as an error, as with
  `contain_symlinks`; `nosuid`, `nodev` and `noexec` hold too.
- A busy mount is not closed (macOS has no lazy unmount): close what uses
  it, or `umount -f HOST_DIR`. When the machine goes, reads fail after some
  seconds instead of hanging.
- Not there: extended attributes (`xattr` is refused), locks across the
  machine and the Mac (`flock` works on the Mac only), Finder file events
  for changes made in the machine. Times are whole seconds. Many small
  files are slower than with `/work` (every file is a round trip over ssh);
  big files read at a few hundred MB/s.

## vmchamp mounts close

```text
Usage: vmchamp mounts close HOST_DIR

Unmount a dir that mounts open mounted, lazily if it is busy (not
on a Mac). Remove the dir if mounts open made it.

Options:
  -h, --help  show this help

Examples:
  vmchamp mounts close ~/mnt/build
```
