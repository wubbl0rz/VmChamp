# vmchamp logs

Show the machine logs on the host.

## Usage

```text
Usage: vmchamp logs [options]

Show the end of each project log on the host; inside the machine, journalctl.

Options:
  --build                 the last image build
  --custom                run_layer and run_user of the custom setup
  --bridge                host requests and network refusals
  --console               the machine console (vm) or output (container)
  --previous              with --console: the vm boot before the last start
  --builder               the builder vm's console and network helper
  --bootstrap             the last builder bootstrap and its network helper
  -f, --follow            keep printing new lines
  --path                  print the log paths only
  --raw                   print the log unchanged, with escape codes
  -m, --machine NAME|DIR  a machine, not the one of this directory; repeatable
  --all                   every machine; with -f also those started later
  --auth                  the login machine of vmchamp auth, not a project
  -h, --help              show this help

Examples:
  vmchamp logs -f -m web -m api
  vmchamp logs --console --raw | less -R
```

### The logs

| log | holds |
|---|---|
| `build` | the last image build |
| `custom` | the output of the custom setup: its `run_layer` build and the runs of `run_user` ([setup](setup.md#custom-setup)) |
| `bridge` | the requests of the machine to the host (`vmchamp-open`, `-copy`, `-forward`), network refusals, in filtered also refused DNS names and rule reloads, and clock corrections |
| `console` | vm: the serial console, with kernel and boot messages and the last words of a crash; container: its output, what `docker logs` shows, no file: systemd's boot status (`[  OK  ] Started …`, failed units) and its early messages |
| `builder` | the console of the builder vm `vmchamp-builder`, last boot (shared by all projects) |
| `builder-net` | the builder's network helper, all boots (`--builder` shows it too) |
| `bootstrap` | the console of the last builder bootstrap |
| `bootstrap-net` | the network helper of the last bootstrap (`--bootstrap` shows it too) |

The logs of the machine itself (journalctl) are in the machine.

`--console --previous` shows the serial console of a vm as it was before the
last `vmchamp start`: after a crash, the last words of the kernel are still
there once the machine runs again. vmchamp keeps one such log per vm (up to
16 MiB, readable only by you) until the next start; `vmchamp rm` removes it.
Without one it is an error (exit 1).

- A reboot inside the machine is no new start on Linux: the boots before and
  after it are both in `--console`. On macOS it starts the vm anew, so the
  boot before it is in `--previous`.
- A container has no previous log: `--console` shows its earlier boots too,
  until the container is made anew.

`--auth` shows the logs above of the login machine of `vmchamp auth`
(`vmchamp-auth`), which no `-m` reaches.

### Output

- Without an option: each log with its last change, path and last 20 lines.
  Lines over 300 characters are cut.
- With a log option: that log in full, through `$PAGER` (else less) on a
  terminal.
- `--path` prints only the paths. A container's console has none: `--path`
  names `docker logs NAME` (or `podman logs`) on stderr instead, and with
  `--console` alone it is an error.
- `-f` shows the last 20 lines, then new ones until Ctrl+C, each prefixed with
  its log's name. It waits for logs and machines that do not exist yet, and
  ends with exit 0 when `vmchamp rm` removes the machine. A container's
  console goes on after a restart with its new boot.
- Escape sequences from the machine are removed, also in pipes and files.
  `--raw` keeps them: `vmchamp logs --console --raw | less -R`.

### Several machines

`-m` more than once shows the logs of each machine named, `--all` those of
every machine `vmchamp ls` lists, stopped ones too.

- Without `-f`: one machine after another, each under a heading with its
  name and directory.
- With `-f`: the lines of all of them interleaved as they are written, each
  prefixed with the machine name (each machine in its own colour; plain
  with `NO_COLOR` or in a pipe), then the log's name:

  ```text
  web console       │ [  OK  ] Started nginx.service
  api console       │ [  OK  ] Reached target multi-user.target
  ```

  The name column is as wide as the longest name. The builder's logs, the
  same for all machines, come once, with no machine name. When `vmchamp rm`
  removes one machine, its logs end; with `-m`, `-f` ends when all of them
  are gone. With `--all`, `-f` goes on until Ctrl+C and follows machines
  made later too (`machine added` on stderr); a longer name widens the
  column from then on.
- `--path` prints the paths of all of them, each once. `--raw` takes one
  machine: it prints a log unchanged, with no machine names. `--all` and
  `-m` do not go together.

`vmchamp rm` also takes `-m` more than once. Every other command takes one
machine: a second `-m` there is an error.
