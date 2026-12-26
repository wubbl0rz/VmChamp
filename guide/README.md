# vmchamp guide

One page per command: its `--help` output, then the details.

- [start](start.md): start the machine, building it if needed, and connect
- [scratch](scratch.md): start a scratch machine without a project and connect
- [stop](stop.md): stop the machine; its disk stays
- [pull](pull.md): fetch the branches of a cloned machine into the project
- [rm](rm.md): remove the machine and what vmchamp keeps of the project
- [move](move.md) (experimental): move a project directory and its data
- [export](export.md) (experimental): write the project with its home into a file
- [import](import.md) (experimental): set up the project of an export file here
- [ls](ls.md): list all machines
- [status](status.md): show the machine, its settings and its problems
- [self](self.md): check the host, change settings, upgrade vmchamp
- [logs](logs.md): show the machine logs on the host
- [setup](setup.md): ask the project settings again
- [features](features.md): list features; make, edit, remove and test your own
- [filter](filter.md): show or change the network rules of mode filtered
- [mounts](mounts.md): share host dirs with the machine, machine dirs with the host
- [auth](auth.md): log in once, reuse it in your machines: Claude Code and Codex (both experimental), ssh keys
- [skill](skill.md): print the skill that teaches AI agents to use vmchamp
- [completion](completion.md): install or print shell completion (bash, zsh or fish)
- [help](help.md): show the overview, or the whole guide
- [unattended](unattended.md): print JSON for programs (agents, scripts, CI)
- [fork](fork.md) (experimental): copy the project to another host over ssh

Also:

- [environment](environment.md): the environment variables vmchamp reads
- [network](network.md): the network modes, how to switch them, how they work
- [install](install.md): the binary, the apt and dnf repos, the AUR, macOS
- [distros](distros.md): the Linuxes a machine can run, what each has, their limits
- [macos](macos.md): how vms run on a Mac (libkrun), its security, what a Mac lacks

`vmchamp help --guide` shows all these pages at once in a pager: a contents
list, then every page.

vmchamp installed from a package (.deb, .rpm or the AUR) has these pages as
man pages too: `man vmchamp`, `man vmchamp-start` for a command,
`man vmchamp-environment` for the environment variables.

<!-- The Usage blocks are generated: run `go test ./cmd/vmchamp -run TestGuideUsage -update` after changing a --help text. The man pages are written from these pages: vmchamp internal manpages DIR. -->
