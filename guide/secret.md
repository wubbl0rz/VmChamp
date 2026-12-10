# vmchamp secret

Let a machine read a secret, such as a token, only when you say yes: from a
host file, your desktop's keyring (KeePassXC, KWallet, GNOME Keyring), rbw,
or a command of yours.

## Usage

```text
Usage: vmchamp secret [-m NAME|DIR]
       vmchamp secret COMMAND [options] ...

List the secrets the project's machine may ask for with
vmchamp-secret, each by a name, with what it may read now.

Commands:
  add      list a secret the machine may ask for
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

- You list secrets for a project, each by a NAME with a comment and where it
  comes from: `vmchamp secret add gh-token ~/.config/gh/token --comment
  'GitHub token for releases'`. Files are never mounted into the machine.
- In the machine, `vmchamp-secret NAME` asks for one:
  `GITHUB_TOKEN=$(vmchamp-secret gh-token) gh release create v1`. The machine
  names only the NAME, never where it comes from. `vmchamp-secret --list` lists the names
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
- Only on a yes is the secret read on the host and goes into the machine, and
  `vmchamp-secret` prints it on stdout, byte for byte.
- Nobody answers in 2 minutes: no. After a no, the same name is refused
  without asking for 60 seconds.
- An allowance ("10 min", "until stop") is for that machine and that name,
  for any process in the machine. Each read under it shows a notice, unless
  notices are off (`vmchamp setup notify=no`).
- The list is per project, in `~/.config/vmchamp/projects/<project>.secrets`
  beside the settings. `vmchamp rm` removes it, `vmchamp move` takes it along,
  a fork starts without one. Changes apply at once, also to a running machine.

### Where a secret comes from

| source | `vmchamp secret add NAME …` | read after the yes |
|---|---|---|
| a host file | `~/.config/gh/token` | the whole file (rules below) |
| the desktop's keyring | `'keyring:Title=npm token'` | the one item with all these attributes |
| rbw (Bitwarden) | `rbw:npm` or `rbw:npm#username` | `rbw get` of that entry: the password, or that field |
| a command of yours | `--cmd -- ~/bin/get-db-pass prod` | what it prints on stdout |

Nothing is kept: each read, also under an allowance, reads again. The
question shows where it comes from (`From: keyring Title=npm token`); the
machine never learns it.

**The keyring** is whatever program is the desktop's Secret Service:
KeePassXC (turn on its Secret Service integration and share a group of the
database), KWallet (Plasma: use KWallet for the Secret Service), or GNOME
Keyring. Only one of them can be it at a time. `keyring:` takes
`ATTR=VALUE` pairs split by commas; a `\` takes the next character as it is
(`\,` for a comma in a value). KeePassXC's attributes are `Title`,
`UserName`, `URL`, `Path` and `Uuid`; others use their own (`service`,
`user`, …). Exactly one item must match. A locked keyring or database asks
you to unlock it in its own window after your yes, never before: a machine
cannot make it ask. A secret of at most 64 KiB.

**rbw** must be in your `PATH` when the machine starts. A locked vault asks
through rbw's pinentry, so set a graphical one (`rbw config set pinentry
pinentry-qt`): vmchamp reads in the background, without a terminal.

**A command** runs on the host, as you, only after your yes, without a
shell: the program and its words as you gave them (`~/bin/get-db-pass prod`;
a program given by name is looked up in your `PATH` once, when you add it).
It gets no input, runs in `/`, and has 90 seconds. Its stdout is the secret,
byte for byte (at most 64 KiB, not empty); a non-zero exit status is a no. It
gets `VMCHAMP_SECRET` (the NAME), `VMCHAMP_PROJECT` (the machine's name) and
`VMCHAMP_PROJECT_DIR`. Its stderr goes only to the bridge log (`vmchamp logs
--bridge`), shortened and without the secret; the machine learns only that
the host could not read it.

A manager or a command gets only part of vmchamp's environment: `HOME`,
`PATH`, the desktop's (`DBUS_SESSION_BUS_ADDRESS`, `DISPLAY`,
`WAYLAND_DISPLAY`, `XDG_*`), the agents' and stores' (`SSH_AUTH_SOCK`,
`GNUPGHOME`, `PASSWORD_STORE_DIR`, `RBW_PROFILE`, `SOPS_AGE_KEY_FILE`,
`VAULT_*`, `BW_SESSION`, `OP_*`), the language's. The program, the dirs in
`PATH` it is found in, and any of these paths must not be in a project
directory, a machine's home, or vmchamp's own directories: a machine can
write there (a `.envrc` that `direnv` loads, say), and must not choose what
runs on the host. The program must be yours or root's, and neither it nor
its directory writable by group or others.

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
(no desktop notice, no terminal to tell); 4 anything else (no bridge, a source
that does not read, too many requests). It says on stderr that it asks, unless
`-q`.

Limits per machine: 3 questions open at once and one per name, 3 requests at
once and then one every 10 seconds, one read of a name at a time.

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
Usage: vmchamp secret add [options] NAME SOURCE
       vmchamp secret add [options] NAME --cmd -- PROGRAM [ARG...]

List SOURCE as NAME: a host file, keyring:ATTR=VALUE,... (the desktop's
keyring) or rbw:ENTRY[#FIELD]; with --cmd, a command that prints it. The
machine asks with vmchamp-secret NAME and gets it only once you say yes.

Options:
  --cmd                   the words after -- are a command that prints it
  --comment TEXT          say what it is; the machine sees it with the name
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token'
  vmchamp secret add npm 'keyring:Title=npm token'
  vmchamp secret add db --cmd -- ~/bin/get-db-pass
```

Adds NAME, or replaces it. SOURCE is a path, or a reference that starts with
`keyring:` or `rbw:`; with `--cmd`, the words after `--` are a command (see
[where a secret comes from](#where-a-secret-comes-from)). A path, or a
command's program, is stored as you give it (under `~` if it is in your home)
and checked now: a file that does not exist yet, a keyring that does not
answer, or rbw not installed is only a warning; what the rules refuse is an
error. `-m` names another project: a machine name or a directory.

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
