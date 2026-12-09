# vmchamp logs

Show the machine's logs on the host.

## Usage

```text
Usage: vmchamp logs [options]

Show the end of each project log on the host; inside the machine, journalctl.

Options:
  --build                 show the last image build
  --bridge                show host requests and network refusals
  --console               show the machine's console (vm) or output (container)
  --builder               show the vm builder's console
  --builder-net           show the vm builder's network helper
  --bootstrap             show the last builder bootstrap
  --bootstrap-net         show the last bootstrap's network helper
  -f, --follow            keep printing new lines
  --path                  print the log paths only
  --raw                   print the log unchanged, with escape codes
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp logs --console --raw | less -R
```

### The logs

| log | holds |
|---|---|
| `build` | the last image build |
| `bridge` | the machine's requests to the host (`vmchamp-open`, `-copy`, `-forward`), network refusals, in filtered also refused DNS names and rule reloads, and clock corrections |
| `console` | vm: the serial console, with kernel and boot messages and the last words of a crash; container: its output, what `docker logs` shows, no file: systemd's boot status (`[  OK  ] Started …`, failed units) and its early messages |
| `builder` | the builder vm's console, last boot (shared by all projects) |
| `builder-net` | the builder's network helper, all boots |
| `bootstrap` | the console of the last builder bootstrap |
| `bootstrap-net` | the network helper of the last bootstrap |

The machine's own logs (journalctl) are in the machine.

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
