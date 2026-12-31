# Network modes

What a machine may reach: its network mode, the setting `network`. Change it
with [`vmchamp setup`](setup.md); `vmchamp status` shows it.

## Modes

| mode | reaches |
|---|---|
| `all` | the internet, the LAN and the host's localhost (at the host alias) |
| `internet` | public addresses only, not the LAN or the host. The default |
| `filtered` | only what the project [network rules](filter.md) allow |
| `closed` | nothing: no network card, no DNS |

### Switch the mode

`vmchamp setup` asks it (the form's row `network`); `vmchamp setup
network=MODE` sets it without asking, so scripts can use it.

```sh
vmchamp setup network=filtered
```

- Between `all`, `internet` and `filtered` a running machine switches at once,
  on vm and container. Connections the new mode refuses end; switching into
  `filtered` ends all of them. A new shell shows the new mode in the prompt.
- Into or out of `closed` a running machine cannot switch. The setting is
  saved; stop and start the machine to apply it.
- A stopped machine gets any new mode at its next start, without a new machine.

### Until the machine stops

`internet (until stop)` and `all (until stop)` in the form, or
`vmchamp setup network=internet-until-stop` (`all-until-stop`), switch a
running machine for now only. The saved setting stays: at the next
`vmchamp stop`, or anything else that ends the machine, it goes back, and the
next start has the setting's mode. Never into or out of `closed`.
A reboot inside a vm keeps it, a reboot inside a container ends it; it
never outlasts `vmchamp stop`.
`vmchamp setup network=MODE` with the setting's mode ends it early, and so
does saving a mode that applies only at the next start (`closed`).
The form offers only what changes something: no `internet (until stop)`
while the setting is `internet` (the default), no `all (until stop)` while it
is `all`, and neither while it is `closed`. The line questions offer both
while the machine runs and the setting is not `closed`; the saved mode's own
`-until-stop` there changes nothing.

`vmchamp status` shows it, e.g. `network internet (until stop, then filtered)`;
`vmchamp unattended status` has `network_until_stop`. In the machine the prompt
shows `(internet until stop)`, and `vmchamp-info` the mode after. Only the
host can switch the mode.

## How it works

In `all`, `internet` and `filtered` the machine is on the vmchamp network. A
helper on the host, netd, lets through what the mode allows and logs refusals
to the bridge log (`vmchamp logs --bridge`). In `internet` and `filtered`,
`start` checks that the machine cannot reach the LAN (in `filtered`, but for
what your rules open).

- **Confined** (Linux): the part of netd that handles the traffic of the
  machine reads none of your files, starts no program and reaches no ssh
  agent, D-Bus or Docker socket. Without Landlock in the kernel files are not
  limited; on a Mac it is not confined.
- **If it dies**, vmchamp starts it again within seconds; open connections end.
  After 6 failed tries in a row it stops trying. Then, for a vm on a Mac and
  for one started by an older vmchamp: `vmchamp stop`, then `vmchamp start`.

| address | what |
|---|---|
| `10.0.2.1` | gateway and DNS (netd) |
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
- `filtered`: only names the rules allow (see [filter](filter.md#dns-and-leaks)).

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

Each mode has a color in the vmchamp output, the machine prompt and
`vmchamp-info`, with a set for dark and one for light terminals. vmchamp asks
the terminal for its background; without an answer a Mac goes by its dark
mode setting, Linux takes dark.
`vmchamp self config theme=dark` (or `light`) fixes it. The machine uses the
set of the last `vmchamp start`.

### The clock

A VM has no NTP. In every mode vmchamp sets the VM's clock to the host's when it is off by
more than 2 seconds: after a start, reboot, pause or host suspend, when the
host's clock jumps, and every 15 minutes. A container uses the host's clock.
