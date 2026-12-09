# vmchamp move (experimental)

Move a project directory and what vmchamp keeps of it.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp move [options] NEWDIR
       vmchamp move --relink [-m NAME]

EXPERIMENTAL: move a project directory with its settings, rules, home
and logs. Stop the machine first; the next start rebuilds it. --relink:
after a plain mv, take over a project whose directory is gone, here.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  --relink                take over a project whose directory is gone, here
  -y, --yes               do not ask
  -h, --help              show this help

Examples:
  vmchamp move -m ~/old/app ~/src/app
  vmchamp move -m myapp ~/src/myapp
  vmchamp move --relink -m myapp
```

vmchamp keeps a project's settings, network rules, timed rules, blocked record,
home and logs on the host under a key made from the directory's path. A plain
`mv` leaves them behind. move takes them along with the directory. The machine
keeps its name.

- The directory moves with a rename: the new path must not exist, its parent
  must, and both must be on one filesystem. For another filesystem, `mv` it
  yourself first; move then takes over only vmchamp's files.
- A stopped machine is removed after asking (`--yes` skips the question); the
  next start makes a new one. `/work` and the home stay; other installed
  software is lost. A running machine is refused: stop it first.
- A new path that has a project of its own is refused: `vmchamp rm` it first.
- `vmchamp start` never takes over a project on its own: after a plain `mv`,
  use `vmchamp move --relink` (below), or `vmchamp move -m NAME NEWDIR`.

## After a plain mv: --relink

A project whose directory is gone (moved or renamed with a plain `mv`, or
deleted) still has its settings, rules, home and logs under its old path.
`vmchamp move --relink`, run in the project's new directory, takes them over
for the current directory, as `vmchamp move -m NAME NEWDIR` would: settings,
network rules, home, logs and the machine's name.

```text
$ cd ~/src/shop && vmchamp move --relink
2 projects lost their directory:
     name   backend    last start  was at
  1  app    container  3d ago      ~/old/app
  2  shop   vm         2h ago      ~/src/myshop
Take which one over here, in /home/me/src/shop? Number or name [none] 2
moved shop to /home/me/src/shop · settings, rules, home, build log
```

- Without NAME, in a terminal, it lists the projects whose directory is gone
  (name, backend, last start, old path) and you pick one by number or name.
  `vmchamp move --relink -m NAME` takes it over directly, also without a terminal.
  Without NAME and without a terminal it fails and lists the candidates.
- The current directory must not be a project yet; NAME must be a project
  whose directory is gone (a project whose directory is there is moved with
  `vmchamp move -m NAME NEWDIR`).
- The machine is handled as move handles it: a stopped one is removed after
  asking (`--yes` skips the question) and made anew at the next start; a
  running one is refused.
- `vmchamp move` without arguments and `vmchamp self status` name
  `vmchamp move --relink` when projects lost their directory;
  `vmchamp rm --leftovers` deletes what is left of them instead.
