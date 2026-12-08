# vmchamp move (experimental)

Move a project directory and what vmchamp keeps of it.

> [!CAUTION]
> Experimental: it works, but rough edges remain.

## Usage

```text
Usage: vmchamp move [options] (NAME | DIR) NEWDIR

EXPERIMENTAL: move a project directory with its settings, rules, home
and logs. Stop the machine first; the next start rebuilds it.

Options:
  -y, --yes   do not ask
  -h, --help  show this help

Examples:
  vmchamp move ~/old/app ~/src/app
  vmchamp move myapp ~/src/myapp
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
- After a plain `mv`, `vmchamp start` in the new directory offers to take over
  a single gone project of the same name, or names the `vmchamp move` to run.
  `vmchamp start --yes` takes it over without asking; without a terminal,
  start fails unless `--yes`.
