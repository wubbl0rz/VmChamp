# vmchamp secret

Let a machine read a host file, such as a token, only when you say yes.

## Usage

```text
Usage: vmchamp secret [-m NAME|DIR]
       vmchamp secret COMMAND [options] ...

List the host files the project's machine may ask to read with
vmchamp-secret, each by a name, with what it may read now.

Commands:
  add      list a host file the machine may ask to read
  rm       take a name off the list
  pending  answer the machines' open requests

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token'
  vmchamp secret pending
```

### How it works

- You list host files for a project, each by a NAME with a comment:
  `vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token for
  releases'`. They are never mounted into the machine.
- In the machine, `vmchamp-secret NAME` asks for one:
  `GITHUB_TOKEN=$(vmchamp-secret gh-token) gh release create v1`. The machine
  names only the NAME, never a path. `vmchamp-secret --list` lists the names
  with their comments, and Tab completes them in bash, zsh and fish.
- The host asks you, in a desktop notice with buttons and at the same time in
  `vmchamp secret pending`. The first answer counts, and the other is taken
  back:

  | answer | in the notice | in `vmchamp secret pending` |
  |---|---|---|
  | this read only | Once | `o` |
  | this read and any for 10 minutes | 10 min | `t` |
  | this read and any until the machine stops | Until stop | `s` |
  | no | Deny | `n` |

  Some desktops show fewer buttons than four; then answer with `vmchamp secret
  pending`. A desktop without buttons in notices gets a plain notice that says
  to run `vmchamp secret pending`.
- Only on a yes does the content go into the machine, and `vmchamp-secret`
  prints it on stdout, byte for byte.
- Nobody answers in 2 minutes: no. After a no, the same name is refused
  without asking for 60 seconds.
- An allowance ("10 min", "until stop") is for that machine and that name,
  for any process in the machine. Each read under it shows a notice, unless
  notices are off (`vmchamp setup notify=no`).
- The list is per project, in `~/.config/vmchamp/projects/<project>.secrets`
  beside the settings. `vmchamp rm` removes it, `vmchamp move` takes it along,
  a fork starts without one. Changes apply at once, also to a running machine.

### What a file must be

Checked when you add it, and again at every read:

- A regular file of yours (not root's or another user's), not writable by
  group or others, at most 64 KiB.
- Not in any project directory, a machine's home, or vmchamp's own
  directories, and reached through no symlink there: a machine can write
  those, and could swap a listed file for a link to another one. Not in
  `/proc`, `/sys`, `/dev` or `/run`.
- `~` is your home. Symlinks elsewhere are followed; the question shows where
  they end. A file that changes while you are asked is refused.

### In the machine

```text
vmchamp-secret [-q] NAME     # the content on stdout
vmchamp-secret --list        # NAME<TAB>comment, a line each
```

Exit status: 0 the content; 1 no (you said no, nobody answered, or asked
again too soon); 2 no such name, or a usage error; 3 nobody to ask on the host
(no desktop notice, no terminal to tell); 4 anything else (no bridge, a file
refused or missing, too many requests). It says on stderr that it asks, unless
`-q`.

Limits per machine: 3 questions open at once and one per name, 3 requests at
once and then one every 10 seconds.

### What it guards, and what not

It guards against the machine: it reads only what you listed, and only when
you say yes. It cannot answer for you: answers come only from your desktop's
notification server or your terminal on the host, which no machine reaches.

It does not guard:

- **Once read, the content is in the machine.** Anything running there can
  copy it, keep it, or send it on. The home is on the host disk:
  `vmchamp-secret x > ~/.token` keeps it.
- **Which process asks.** The notice shows what the machine says asks, but the
  machine could say anything. An allowance holds for every process in it.
- **Where it goes.** In network `filtered` the content can only leave to hosts
  the rules allow (for a GitHub token: github.com, where it goes anyway);
  `closed` lets it go nowhere; `all` and `internet` let it go anywhere.
  `vmchamp secret add` warns about those.
- **Your own host.** A program on the host that runs as you could fake a
  terminal for `vmchamp secret pending`, or just read the file itself. This
  makes scripted answers awkward, not impossible.

The comments are shown in the machine: put no secrets in them.

## vmchamp secret add

```text
Usage: vmchamp secret add [options] NAME PATH

List the host file PATH as NAME: the machine may ask for it with
vmchamp-secret NAME, and gets it only once you say yes. Applies at once.

Options:
  --comment TEXT          say what it is; the machine sees it with the name
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token'
  vmchamp secret add -m myapp npm-token ~/.npmrc
```

Adds NAME, or replaces it. The path is stored as you give it (under `~` if it
is in your home) and checked now: a file that does not exist yet is only a
warning, one the rules above refuse is an error. `-m` names another project: a
machine name or a directory.

## vmchamp secret rm

```text
Usage: vmchamp secret rm [-m NAME|DIR] NAME

Take NAME off the list; what you allowed for it ends at once.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp secret rm gh-token
```

What you allowed for NAME ends at once.

## vmchamp secret pending

```text
Usage: vmchamp secret pending

Answer the machines' open requests, newest first: o once, t 10 min,
s until the machine stops, n deny. Without a terminal it only lists them.

Options:
  -h, --help  show this help

Examples:
  vmchamp secret pending
```

At a terminal it shows the open requests of all machines, newest first, and
updates as they come and go:

```text
pending secret requests · newest first

› 16:42:10  app  gh-token  GitHub token for releases  ~/.config/gh/token

    app (network filtered) wants gh-token: asked 12 s ago, waits 108 s more

    ↑↓ choose · o once · t 10 min · s until stop · n deny · Esc back
```

Without a terminal it only lists them, and answers nothing: answers come from
you, never from a script. This is the one command whose output depends on a
terminal.

```text
  ID    ASKED     MACHINE  NAME      COMMENT
  4711  16:42:10  app      gh-token  GitHub token for releases
answer in the desktop notice, or run vmchamp secret pending at a terminal
```

`vmchamp secret` alone lists the project's secrets, what it may read now, and
how many requests wait:

```text
secrets of app (~/src/app)
  gh-token  ~/.config/gh/token  GitHub token for releases  allowed 7 min more
2 requests pending: vmchamp secret pending
```

The bridge log (`vmchamp logs --bridge`) has a line for each request and each
answer, never the content. `vmchamp unattended status` lists the names, what
is allowed until when, and how many requests wait.
