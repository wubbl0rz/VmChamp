# vmchamp stop

Stop the machine; its disk stays.

## Usage

```text
Usage: vmchamp stop [-m NAME|DIR]

Stop the project machine. Its programs end; its disk stays.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp stop
  vmchamp stop -m myapp
```

- A vm shuts down cleanly: vmchamp asks its systemd over ssh (the power button
  only when that fails), so no program in it can refuse, as a desktop does for
  unsaved files. A program that ignores the request to end is killed after 15
  to 45 seconds; a unit with its own `TimeoutStopSec` keeps that. After 60 seconds
  vmchamp ends the vm and names what it still waited for.
- A container gets systemd's shutdown signal; after 30 seconds the engine kills it.
- Every program in the machine ends: ssh sessions, editor servers, builds,
  containers. Unsaved work is lost. Forwarded ports close, a network mode
  until stop ends (the next start has the saved one), and `vmchamp-open`,
  `vmchamp-copy`, `vmchamp-forward` and `vmchamp-notify` stop.
- Directories opened with `vmchamp mounts open` are closed first; a busy one
  is unmounted lazily.
- Everything else stays: installed software, `/work`, the home, settings,
  rules and the ssh entry. `vmchamp start` starts it again.
- `poweroff` in the machine stops it too.
- On a Mac `vmchamp stop` also gives back the disk space of files deleted in a
  vm. After a `poweroff` inside, the next start does.
