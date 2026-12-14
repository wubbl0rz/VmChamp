# vmchamp auth

Logins your machines share: one Claude Code login for your machines
(experimental), and chosen keys of vmchamp's own ssh agent
([ssh](#ssh-vmchamps-own-ssh-agent)).

> Claude Code's part is experimental. May break with a Claude Code update. I'm no lawyer, but as I
> read Anthropic's terms this is OK: your own login, your own machines, the
> unmodified Claude Code.

## Usage

```text
Usage: vmchamp auth [claude|ssh COMMAND]

Show the logins your machines share: claude, ssh (vmchamp's agent).

EXPERIMENTAL:
  May break with a Claude Code update. I'm no lawyer, but as I read
  Anthropic's terms this is OK: your own login, your own machines, the
  unmodified Claude Code.

Commands:
  claude  share one Claude Code login with your machines (experimental)
  ssh     vmchamp's own ssh agent: chosen keys for machines, asks if you want
  add     give the project's machine a tool's login: claude, ssh
  rm      take a tool's login out of the project's machine

Options:
  -m, --machine NAME|DIR  add, rm: the machine, not this directory's
  --confirm               ssh add: ask before each use of the key
  --name NAME             ssh add: the key's name
  -h, --help              show this help

Examples:
  vmchamp auth
  vmchamp auth ssh add -m api ~/.ssh/github
```

`vmchamp auth` shows each tool's status. Claude Code's, as
`vmchamp auth claude status` shows it: the login machine, until when the
token holds, when the sign-in ends and the machines with `auth = claude`
(never the token). Then ssh's, as `vmchamp auth ssh` shows it: vmchamp's
agent, its keys and the machines with `auth = ssh`. Problems come last, each
with the command that fixes it:

```text
claude  logged in · experimental
    login machine  auth · stopped · starts to renew
    claude code    2.1.346 · updated 5h ago
    token          until 21:46 (7h12m left) · renewed 5h ago
    sign-in        until Mon 11.01. (28 days left)

machines
  name  state    login
  api   running  up to date
  web   stopped  at its next start

ssh  agent ready · 2 keys loaded · vmchamp's own agent, chosen keys
    agent    /run/user/1000/vmchamp/auth/ssh/agent.sock

keys
  name     type     fingerprint          state   file
  github   ed25519  SHA256:Xk3fA1b2c9Qe…  loaded  /home/me/.ssh/github
  signing  ed25519  SHA256:b7LmT0aZ4kPw…  loaded  /home/me/.ssh/signing

machines
  name  state    keys                     agent
  api   running  github, signing:confirm  forwarded
```

Without a login yet:

```text
claude  not logged in · experimental
    login machine  auth · not made yet

machines
  name  state    login
  api   running  none yet

ssh  no keys yet · vmchamp's own agent, chosen keys

warning: no shared Claude Code login yet
  vmchamp auth claude login
hint: no machine has a key of vmchamp's agent yet
  vmchamp auth ssh add -m NAME ~/.ssh/KEY
```

The header says `logged in` (green), `not logged in` (yellow) or
`sign-in ended` (red, with an `error:` naming `vmchamp auth claude login`).

Without it, Claude Code in each machine logs in by itself (`/login`), one
browser login per machine. With it you log in once:

1. `vmchamp auth claude login` makes the login machine `auth`, a scratch
   machine (a container when Docker or Podman is there, else a small vm: 1
   CPU, 1 GiB) with the feature `mise`, without sudo, in network mode
   `filtered` with one rule: `allow name/https @claude-code:@https`. It
   installs Claude Code there with mise (below) and runs `claude auth
   login`: open the URL it shows in your browser and paste the code back.
   Then it stops the login machine.
2. `vmchamp auth add -m NAME claude` for each machine that should use it
   (none by default; it sets the setting `auth`, the setup form's row
   `logins`). It applies at once, also to a running machine.

Claude Code in the login machine is the only one that logs in and refreshes
the login; vmchamp never talks to Anthropic itself. The login machine runs
only while it is needed: a few minutes around each renewal of the token
(below), and for `vmchamp auth claude login`, `refresh` and `logout`. It is
stopped the rest of the time; `vmchamp auth` says so
(`auth · stopped · starts to renew`). It has no sudo: it holds the refresh
token and needs root for nothing.

### Install and updates

mise installs Claude Code in the login machine:
`MISE_MINIMUM_RELEASE_AGE=24h mise use -g claude-code@latest`, the newest
release that is at least a day old, from Anthropic's GitHub releases with
their checksums. It runs again when the login machine is started for a
renewal (or by `login` or `refresh`) and the last update is a day or more
ago: there is no timer of its own, and no start only to update. The bridge
that renewed logs the version before and after (`vmchamp logs --bridge`);
`vmchamp auth` shows the version and when it was last updated. Claude
Code's own auto-updater is off there (`DISABLE_AUTOUPDATER=1` whenever
vmchamp runs `claude`).

mise needs `@mise` (its version lists) and `@github` (the releases). Only
while it runs, the login machine's rules get
`allow name/https @mise:@https` and `allow name/https @github:@https`, both
with the note `# vmchamp auth: while installing Claude Code`; they go right
after, also when it fails, and a start of the login machine takes out any a
crash left.
Why not for good: the login machine holds the refresh token, and GitHub
takes uploads. Rules of your own are never touched.

### How it works

- After a login and after each renewal vmchamp reads the login machine's
  login, with the refresh token left behind in the machine: only the access
  token, when it expires and its scopes leave it. The host keeps that in
  its runtime dir
  (`$XDG_RUNTIME_DIR/vmchamp/auth/claude-token`, mode 0600; gone after a
  reboot; another setup, e.g. one with its own `VMCHAMP_DIR`, has its own
  under `vmchamp/setup-<hash>/auth/`), and next to it when the sign-in ends (`claude-ends`, a date, no
  secret; it never goes into a machine).
- The bridge of each machine with `auth = claude` writes the token into the
  machine's `~/.claude/.credentials.json` as the machine's user: a new file
  of mode 0600, renamed over the old one, other entries kept (connectors'
  logins). `vmchamp start` does it once before the session, so Claude Code
  starts with a valid login. A new token reaches the machines within seconds;
  Claude Code there takes it without a restart.
- A machine whose Claude Code has a login of its own (a refresh token in its
  credentials file) is left alone: vmchamp never overwrites nor removes it.
- `vmchamp auth rm claude` (or `vmchamp setup auth=none`) takes the login
  out of the machine again, as does
  `vmchamp auth claude logout` from every machine.

### Refresh

A token holds about 8 hours. Claude Code renews it only in its last
minutes: `claude doctor` renews it when 5 minutes or less are left or it has
expired, `claude auth status` never does, and an idle running `claude` did
not either (tried with Claude Code 2.1.346). So a renewal cannot be done
hours ahead, and the login machine need not run in between:

- The bridges of the running machines with `auth = claude` watch the
  token's expiry on the host. 10 minutes before it, one of them (a lock
  picks one) starts the login machine, so it is up in time, and updates
  Claude Code there if that is due. In the token's last 4 minutes it runs
  `claude doctor` there, reads the new token and stops the login machine
  again. The other bridges hand the new token on within seconds.
- A start or a renewal that fails is tried again every minute, the login
  machine left up, also after the token has expired (after 30 minutes of
  failing, every 5 minutes): the sign-in holds for weeks, so the first try
  that works brings a new token to every machine, and only then the login
  machine stops. Meanwhile `vmchamp auth` says what fails, since when, and
  names `vmchamp auth claude refresh`.
- No machine with `auth = claude` running: nothing happens, the token may
  expire. The next `vmchamp start` of such a machine, with the token
  expired or in its last 4 minutes, starts the login machine, has it renew
  the login first (so Claude Code in the machine starts with a valid one)
  and stops it again. `vmchamp auth claude refresh` does the same by hand.

### When the sign-in ends

The login itself (its refresh token) ends about a month after
`vmchamp auth claude login`; `vmchamp auth` shows when. A machine's start
says so from 3 days before. Then run `vmchamp auth claude login` again on
the host: never `/login` inside a machine, which makes a login of the
machine's own that vmchamp then leaves alone.

### What it does not do

- It does not log the host's own Claude Code in, nor read the host's
  `~/.claude`.
- No renewal while no machine with `auth = claude` runs: the token on the
  host expires, and the next start of such a machine renews it first.
- Do not work in the login machine: whoever used it last stops it, also
  while you are in it.
- The access token in a machine can be read by whatever runs there as its
  user, for up to 8 hours, as with a login of its own.

The bridge's log (`vmchamp logs --bridge`) names a token by a short
fingerprint and its expiry, never the token itself.

### ssh: vmchamp's own ssh agent

A machine with `auth = ssh` gets only the keys you give it, and asks you
before each use of those you add with `--confirm`:

```sh
vmchamp auth ssh add -m api ~/.ssh/github            # api may use it
vmchamp auth ssh add -m api --confirm ~/.ssh/signing # asks each time
```

- **vmchamp's agent.** An OpenSSH `ssh-agent` of vmchamp's own, one per
  setup, its socket in the runtime dir
  (`$XDG_RUNTIME_DIR/vmchamp/auth/ssh/agent.sock`). `ssh-add` loads a key
  into it and asks for the passphrase itself; vmchamp never reads a private
  key. The agent holds the keys in memory only: after a reboot they are
  gone, and the next `vmchamp start` of a machine that has them loads them
  again, first thing (`ssh-add` asks for passphrases then). A key that does
  not load stops the start with an error naming `vmchamp auth ssh load`;
  so does one with a passphrase without a terminal to ask on. No lifetime: a key stays until a reboot,
  `vmchamp auth ssh unload`, or until no machine has it any more.
- **What vmchamp records** of a key, in `~/.config/vmchamp/ssh-keys/NAME.toml`:
  its name, the path of the private key and the SHA256 fingerprint of its
  `.pub` (no secret). A key file whose key is not that one any more is not
  loaded (`refused` in the status). Keys in a folder a machine has (a
  project dir, a mount, vmchamp's data) or with a dir on their way others
  may write to are refused: a machine could swap them.
- **What the machine sees.** Each machine gets its own socket
  (`…/auth/ssh/m-NAME.sock`), served by its bridge on the host: a filter
  in front of vmchamp's agent. It lists only the machine's keys (setting
  `ssh_keys`, by their names), signs only with them and refuses all else
  (adding, removing, locking keys). The machine's ssh entry forwards it
  (`ForwardAgent "<socket>"`), from its next start; editors'
  (`vmchamp-open`) and root's never. Agent forwarding needs OpenSSH 8.2 on
  the host.
- **Confirm.** For a key with `:confirm` (`ssh_keys = ["signing:confirm"]`)
  each use waits for you, at most a minute, then it is denied. The host
  shows a notification: `api wants to sign a git commit or tag with
  signing`, or `log in as git@github.com` (the host named by the machine's
  checked session binding and your `known_hosts`), with two code words:
  `vmchamp-confirm crazy-fox` typed in the machine allows that one use,
  `vmchamp-confirm 10m crazy-fox` that key in that machine for 10 minutes;
  two wrong tries deny it. Without a desktop (over ssh) the notice comes
  as OSC 777 in your terminal. Where neither reaches you, the use is
  denied at once (a line in the bridge's log says so).
  The machine never sees the words before you type them. Never through
  the terminal alone: whatever runs in the machine writes to it too.
- **git signing** works through it: `git config gpg.format ssh`,
  `git config user.signingkey "key::$(cat ~/.ssh/signing.pub)"` and
  `git config commit.gpgsign true` in the machine (vmchamp writes no git
  config); git asks the agent, and a `:confirm` key asks you per commit.

The bridge's log (`vmchamp logs --bridge`) has a line per use:
`ssh agent: sign a git commit or tag with signing · signed` (never data).
While a machine may use a key, whatever runs in it as its user can sign
with it: log in where the key may, push where it may push. It cannot read
or copy the key. For machines you trust less, use `--confirm`, and keys
that may do little (a deploy key, a signing key). Keys that are no files
(a password manager's agent, a hardware key) are not supported yet.

### Codex and Antigravity

`vmchamp auth` is for Claude Code only. For the others, log in once in each
machine; the login stays in the machine's home:

- OpenAI's Codex CLI: `codex login --device-auth` in the machine (open the
  URL on the host, enter the code). Its refresh tokens are used once and
  replaced, so one `~/.codex/auth.json` copied into several machines logs
  them out in turn: never copy it between machines.
- Google's Antigravity CLI: run `agy` over ssh; it shows a URL to open on
  the host and takes the code back. A running `agy` does not read a new
  login from its file, and Google's terms forbid using its tokens outside
  its own runtime: there is no shared login for it.

In network mode `filtered`, the groups `@codex` and `@antigravity` allow
what each needs (`vmchamp filter groups`):
`vmchamp filter add allow name/https @codex:@https`. Neither has its
telemetry. Codex's installer falls back to GitHub (`@github`); Antigravity's
downloads come from `storage.googleapis.com`, which serves anyone's buckets,
so it is not in the group: allow it only while you install or update.

## vmchamp auth add

```text
Usage: vmchamp auth add [-m NAME|DIR] TOOL...

Give the project's machine a login: claude within seconds; ssh
(keys of vmchamp's agent) from the next vmchamp start.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp auth add claude
  vmchamp auth add -m api claude ssh
```

It adds the tools to the machine's setting `auth`. `claude`: its bridge
hands the login on within seconds, no restart. `ssh`: the next
`vmchamp start` writes the agent into the machine's ssh entry, no restart
([ssh](#ssh-vmchamps-own-ssh-agent)); without keys it hints at
`vmchamp auth ssh add`. In network mode `filtered` without a rule for
`@claude-code` it shows the command that adds one (it never adds it itself):
`vmchamp filter add -m NAME allow name/https @claude-code:@https`. Without a
shared login on the host it warns
`claude: no shared login yet: vmchamp auth claude login` (or that the sign-in
ended), and so do the setup form's row `logins` and the machine's start; the
setting is saved anyway, and the machine gets the login once there is one.

## vmchamp auth rm

```text
Usage: vmchamp auth rm [-m NAME|DIR] TOOL...

Take a login out of the project's machine: claude within seconds
(one of its own stays), ssh from the next vmchamp start.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp auth rm claude
  vmchamp auth rm -m api ssh
```

It takes the tools out of the setting `auth`. `claude`: within seconds the
bridge takes the login out of the machine; a login of the machine's own
stays. `ssh`: the next `vmchamp start` writes the ssh entry
without the agent.

## vmchamp auth ssh

```text
Usage: vmchamp auth ssh [COMMAND]

vmchamp's own ssh agent: a machine with auth = ssh sees and uses only
the keys you gave it, and asks you first for those with --confirm.

Commands:
  status  show vmchamp's ssh agent, its keys and the machines that use them
  add     give the project's machine a key: auth ssh add ~/.ssh/KEY
  rm      take a key from the project's machine
  load    load every key into vmchamp's agent (after a reboot)
  unload  take every key out of vmchamp's agent now

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh add -m api ~/.ssh/github
  vmchamp auth ssh
```

Without a command, `status`. `vmchamp auth ssh --help` and each command's
help say the rest; [ssh](#ssh-vmchamps-own-ssh-agent) how it works.

## vmchamp auth ssh status

```text
Usage: vmchamp auth ssh status

Show vmchamp's agent, its keys (name, fingerprint, loaded or not) and
the machines with auth = ssh with their keys.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh status
```

## vmchamp auth ssh add

```text
Usage: vmchamp auth ssh add [-m NAME|DIR] [--confirm] [--name NAME] FILE

Give the project's machine the private key FILE (.pub beside it):
ssh-add loads it into vmchamp's agent; vmchamp keeps no secret.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  --confirm               ask before each use (notification, code words)
  --name NAME             the key's name (default: its file name)
  -h, --help              show this help

Examples:
  vmchamp auth ssh add ~/.ssh/github
  vmchamp auth ssh add -m api --confirm ~/.ssh/id_ed25519
```

```text
added key github to api · fingerprint SHA256:Xk3fA1b2c9QeR7uVwYz0aBcDeFgHiJkLmNoPqRsTuVw
  the next vmchamp start -m api writes the agent into its ssh entry, no restart
```

A key of that name with another file or fingerprint is refused (take
another `--name`); the same key under another name too.

## vmchamp auth ssh rm

```text
Usage: vmchamp auth ssh rm [-m NAME|DIR] KEY

Take the key KEY from the project's machine, at once. A key no
machine has any more is forgotten and taken out of vmchamp's agent.

Options:
  -m, --machine NAME|DIR  the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp auth ssh rm github
```

## vmchamp auth ssh load

```text
Usage: vmchamp auth ssh load

Load every recorded key into vmchamp's agent, after a reboot say;
ssh-add asks for passphrases. A start loads its machine's itself.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh load
```

## vmchamp auth ssh unload

```text
Usage: vmchamp auth ssh unload

Take every key out of vmchamp's agent now; what machines have stays
recorded. The next start or auth ssh load loads them again.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh unload
```

## vmchamp auth claude

```text
Usage: vmchamp auth claude COMMAND

Log Claude Code in once, in the login machine auth; machines with
auth = claude get its access token, never its refresh token.

EXPERIMENTAL:
  May break with a Claude Code update. I'm no lawyer, but as I read
  Anthropic's terms this is OK: your own login, your own machines, the
  unmodified Claude Code.

Commands:
  status   show the login, its token and the machines that get it
  login    log Claude Code in, in the login machine (made at first)
  refresh  start the login machine, renew the token there, stop it
  logout   log Claude Code out there; machines lose the login

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude login
  vmchamp auth add -m api claude
```

## vmchamp auth claude status

```text
Usage: vmchamp auth claude status

Show the login machine auth (stopped but to renew), its token and sign-in
end, and the machines with auth = claude: whether each has the token.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude status
```

Claude Code's part of `vmchamp auth` above. For each machine with
`auth = claude`: whether it is running, and what its bridge last handed on
(column `login`): `up to date` (the current token), `update pending`
(running with an older one), `at its next start` (stopped: its start hands
on the current one), `none yet`, or `own login` (a login of its own, left
alone). The bridge notes that
on the host next to the token (`claude-machines/` in the same dir: the
token's fingerprint and expiry, never the token), so the status asks no
machine. A stopped machine keeps the last token it got until its start
hands on the current one.

After a host reboot the host's copy of the token is gone (it lives in the
runtime dir): `vmchamp auth claude login` starts the login machine, reads
its login again (no browser: it is still logged in) and stops it.

## vmchamp auth claude login

```text
Usage: vmchamp auth claude login

Log Claude Code in with your browser, in the login machine auth (made
at first, stopped after). From then on it starts only to renew the token.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude login
```

Run it in a terminal: the browser login needs one. Run again when already
logged in, it starts the login machine, reads its login again and stops it.
A login machine made by an older vmchamp (with sudo, kept running) works
on; to get the new one, `vmchamp rm -m auth` and log in again.

## vmchamp auth claude refresh

```text
Usage: vmchamp auth claude refresh

Start the login machine, have Claude Code renew the token, read it
and stop it again. It renews only in the last minutes: mostly a re-read.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude refresh
```

Starts the login machine, runs `claude doctor` there, saves the token and
the sign-in end on the host and stops the login machine again:

```text
auth  token until 21:46 · sign-in ends Mon 11.01. 13:10
```

Claude Code renews the token only in its last minutes, so before that this
mostly reads it again. Without a login there it says
`not logged in: vmchamp auth claude login`.

## vmchamp auth claude logout

```text
Usage: vmchamp auth claude logout

Log Claude Code out in the login machine. The machines' bridges take the
login out of them; the login machine stays, stopped (vmchamp rm -m auth).

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude logout
```

Runs `claude auth logout` in the login machine (started for it, stopped
after) and removes the host's copy; within seconds the bridges take the login out
of the machines with `auth = claude`. `vmchamp rm -m auth` removes the login
machine itself.

Claude Code's logout also asks Anthropic to revoke the login (Claude Code
2.1.326 and newer) and says so when that is not confirmed.

**If a token got out:** a machine only ever has the access token, valid
for at most about 8 hours, never the refresh token. Run
`vmchamp auth claude logout`, and to be sure revoke the login at
<https://claude.ai/settings/claude-code> (or Settings, Account, "Log out of
all devices"). Then `vmchamp auth claude login` again.
