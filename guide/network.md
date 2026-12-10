# vmchamp network

Show or change what the machine may reach: its network mode.

## Usage

```text
Usage: vmchamp network [-m NAME|DIR]
       vmchamp network [--for DURATION] [-m NAME|DIR] MODE

Show or change the machine's network mode: all, internet, filtered
or closed. It never asks, so scripts can use it.

Options:
  --for DURATION          switch for DURATION only (1m to 24h), then back
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp network
  vmchamp network filtered
  vmchamp network --for 10m internet
```

### Modes

| mode | reaches |
|---|---|
| `all` | the internet, the LAN and the host's localhost (at the host alias) |
| `internet` | public addresses only, not the LAN or the host. The default |
| `filtered` | only what the project's [network rules](filter.md) allow |
| `closed` | nothing: no network card, no DNS |

### Switch the mode

Change the mode with `vmchamp network MODE`. It asks nothing, so scripts can use
it. `vmchamp setup` asks the same setting.

```sh
vmchamp network filtered
```

- Between `all`, `internet` and `filtered` a running machine switches at once,
  on vm and container. Connections the new mode refuses end; switching into
  `filtered` ends all of them. A new shell shows the new mode in the prompt.
- Into or out of `closed` a running machine cannot switch. The setting is
  saved; stop and start the machine to apply it.
- A stopped machine gets any new mode at its next start, without a new machine.
- The filter view (`vmchamp filter`, key `m`) switches the mode too.

### Switch for a while

`vmchamp network MODE --for DURATION` switches a running machine for 1m to 24h,
e.g. `10m` or `1h30m`. The saved setting stays; when the time is up the machine
goes back by itself (the helper on the host keeps the time). Never into or out
of `closed`. A stop, a new start, another switch, or `vmchamp network` with the
machine's own mode ends it early.

`vmchamp network` and `vmchamp status` show the end and the time left. In the
machine the prompt shows it, e.g. `(internet until 14:32)`. Only the host can
switch the mode.

### How it works

In `all`, `internet` and `filtered` the machine is on vmchamp's own network. A
helper on the host, `vmchamp netd`, lets through what the mode allows and logs
refusals to the bridge log (`vmchamp logs --bridge`). `start` checks that the
machine cannot reach the LAN.

| address | what |
|---|---|
| `10.0.2.1` | gateway and DNS (the helper) |
| `10.0.2.15` | the machine |
| `10.0.2.254` | the host alias: the host's localhost |

If the host uses or routes `10.0.2.0/24` (inside another vmchamp machine,
behind a NAT, on many cloud and CI machines), the machine gets the first free
of `10.0.3.0/24`, `10.0.4.0/24`, `10.0.5.0/24`, `172.16.2.0/24`,
`172.16.3.0/24`. `vmchamp status` shows it.

### DNS

- `all`: the host's resolver, including LAN and host names (`printer.local`).
- `internet`: the host's resolver, but no LAN names, no reverse lookups of
  private addresses, and no answers that point to private or the host's own
  addresses.
- `filtered`: only names the rules allow (see [filter](filter.md)).

### The host alias

Through the host alias a machine reaches what listens on the host's localhost:
in `all`, and in `filtered` with a rule for `@host`. It never reaches the ssh
port of a vmchamp machine, nor a port of `vmchamp-forward`.

### Containers

A container machine has no network of the engine's. The helper reaches it
through a tap device, so every container gets `/dev/net/tun` and `NET_ADMIN` in
its own network namespace, never `CAP_SYS_ADMIN`. The engine's host needs
`/dev/net/tun` (`sudo modprobe tun`); rootless Podman needs read and write
access to it.

### Mode closed

Nothing gets out; `start` checks that. Packages come only from the image, or
you copy them in through `/work` or scp. `vmchamp-open`, `vmchamp-copy` and
`vmchamp-forward` still work. On vm, ssh goes over a vsock device that vmchamp
embeds.

### Colors

Each mode has a color in vmchamp's output, the machine's prompt and
`vmchamp-info`, with a set for dark and one for light terminals. vmchamp asks
the terminal for its background; no answer means dark.
`vmchamp self config theme=dark` (or `light`) fixes it. The machine uses the
set of the last `vmchamp start`.

### The clock

A VM has no NTP. The helper sets the VM's clock to the host's when it is off by
more than 2 seconds: after a start, reboot, pause or host suspend, when the
host's clock jumps, and every 15 minutes. A container uses the host's clock.
