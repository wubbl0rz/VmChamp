# vmchamp auth

Logins your machines share: one Claude Code login for your machines
(experimental), and your ssh agent ([ssh](#ssh-your-ssh-agent)).

> Claude Code's part is experimental. May break with a Claude Code update. I'm no lawyer, but as I
> read Anthropic's terms this is OK: your own login, your own machines, the
> unmodified Claude Code.

## Usage

```text
Usage: vmchamp auth [claude COMMAND]

Show the logins your machines share: Claude Code's and your ssh
agent's (ssh has no login machine and no login command).

EXPERIMENTAL:
  May break with a Claude Code update. I'm no lawyer, but as I read
  Anthropic's terms this is OK: your own login, your own machines, the
  unmodified Claude Code.

Commands:
  claude  share one Claude Code login with your machines (experimental)
  add     give the project's machine a tool's login: claude, ssh
  rm      take a tool's login out of the project's machine

Options:
  -m, --machine NAME|DIR  add, rm: the machine, not this directory's
  -h, --help              show this help

Examples:
  vmchamp auth
  vmchamp auth claude login
  vmchamp auth add -m api ssh
```

`vmchamp auth` shows each tool's status. Claude Code's, as
`vmchamp auth claude status` shows it: the login machine, until when the
token holds, when the sign-in ends and the machines with `auth = claude`
(never the token). Then ssh's: the host's ssh agent and the machines with
`auth = ssh`. Problems come last, each with the command that fixes it:

```text
claude  logged in · experimental
    login machine  auth · running · Claude Code 2.1.346 · updated 5h ago
    token          until 21:46 (7h12m left) · renewed 5h ago
    sign-in        until Mon 11.01. (28 days left)

machines
  name  state    login
  api   running  up to date
  web   stopped  at its next start

ssh  agent ready · 2 keys

machines
  name  state    agent
  api   running  forwarded
```

Without a login yet:

```text
claude  not logged in · experimental
    login machine  auth · not made yet

machines
  name  state    login
  api   running  none yet

ssh  no agent

warning: no shared Claude Code login yet
  vmchamp auth claude login
warning: no ssh agent on the host · SSH_AUTH_SOCK is not set
  eval "$(ssh-agent)" && ssh-add
hint: no machine has auth = ssh yet
  vmchamp auth add -m NAME ssh
```

The header says `logged in` (green), `not logged in` (yellow) or
`sign-in ended` (red, with an `error:` naming `vmchamp auth claude login`).

Without it, Claude Code in each machine logs in by itself (`/login`), one
browser login per machine. With it you log in once:

1. `vmchamp auth claude login` makes the login machine `auth`, a scratch
   machine (a container when Docker or Podman is there, else a vm) with the
   feature `mise`, in network mode `filtered` with one rule:
   `allow name/https @claude-code:@https`. It installs Claude Code there with
   mise (below) and runs `claude auth login`: open the URL it shows in your
   browser and paste the code back.
2. `vmchamp auth add -m NAME claude` for each machine that should use it
   (none by default; it sets the setting `auth`, the setup form's row
   `logins`). It applies at once, also to a running machine.

The login machine keeps running; Claude Code there is the only one that logs
in and refreshes the login. vmchamp never talks to Anthropic itself.

### Install and updates

mise installs Claude Code in the login machine:
`MISE_MINIMUM_RELEASE_AGE=24h mise use -g claude-code@latest`, the newest
release that is at least a day old, from Anthropic's GitHub releases with
their checksums. The login machine's bridge runs it again once a day (the
first time a few minutes after it starts) and logs the version before and
after (`vmchamp logs --bridge -m auth`). Claude Code's own auto-updater is
off there (`DISABLE_AUTOUPDATER=1` whenever vmchamp runs `claude`).

mise needs `@mise` (its version lists) and `@github` (the releases). Only
while it runs, the login machine's rules get
`allow name/https @mise:@https` and `allow name/https @github:@https`, both
with the note `# vmchamp auth: while installing Claude Code`; they go right
after, also when it fails, and a bridge start takes out any a crash left.
Why not for good: the login machine holds the refresh token, and GitHub
takes uploads. Rules of your own are never touched.

### How it works

- The login machine's bridge reads its login every minute, with the refresh
  token left behind in the machine: only the access token, when it expires
  and its scopes leave it. The host keeps that in its runtime dir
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
not either (tried with Claude Code 2.1.346). So in the token's last 4
minutes the login machine's bridge runs `claude doctor` there, at most once a
minute, and hands the new token on.

That needs the login machine running. A machine's `vmchamp start` with the
token expired or in its last 4 minutes starts the login machine if it is
stopped and has it renew the login first, so Claude Code in the machine
starts with a valid one. `vmchamp auth claude refresh` does the same by hand.

### When the sign-in ends

The login itself (its refresh token) ends about a month after
`vmchamp auth claude login`; `vmchamp auth` shows when. A machine's start
says so from 3 days before. Then run `vmchamp auth claude login` again on
the host: never `/login` inside a machine, which makes a login of the
machine's own that vmchamp then leaves alone.

### What it does not do

- It does not log the host's own Claude Code in, nor read the host's
  `~/.claude`.
- No refresh while the login machine is stopped: the machines keep the last
  token until it expires. A machine's start brings the login machine up.
- The access token in a machine can be read by whatever runs there as its
  user, for up to 8 hours, as with a login of its own.

The bridge's log (`vmchamp logs --bridge`) names a token by a short
fingerprint and its expiry, never the token itself.

### ssh: your ssh agent

`vmchamp auth add -m NAME ssh` (or the tick `ssh` in setup's row `logins`,
or `vmchamp setup auth=ssh`) makes ssh forward the host's ssh agent into the
machine: git over ssh and ssh to other hosts in it use your keys, which stay
on the host. vmchamp writes `ForwardAgent yes` into the machine's ssh entry
(`NAME.vmchamp`) at its next `vmchamp start`; a running machine needs no
restart, only that start, and a session opened after it gets the agent.
Never the alias editors use (`vmchamp-open`), nor root's.

ssh has no login machine and no login of vmchamp's: the host's agent is the
login. Without one (`SSH_AUTH_SOCK` unset or not a socket), the setup form,
`vmchamp auth add ssh` and `vmchamp auth` warn
`ssh: no ssh agent on the host (SSH_AUTH_SOCK)`; the setting is saved
anyway. `vmchamp auth` counts the agent's keys (`ssh-add -l`) and shows only
the number. For each machine with `auth = ssh` it says whether its ssh
entry forwards the agent yet (`forwarded`) or does from its next start.

Whatever runs in the machine as its user can use the agent while a session
is open: sign with your keys, not read them. Turn it on only for machines
you trust that far.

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

Give the project's machine a login: claude within seconds, ssh
(your ssh agent) from the next vmchamp start. No restart.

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
([ssh](#ssh-your-ssh-agent)); without an ssh agent on the host it warns
`ssh: no ssh agent on the host (SSH_AUTH_SOCK)`. In network mode `filtered` without a rule for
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
stays. `ssh`: the next `vmchamp start` writes the ssh entry without the
agent.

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
  login    start the login machine and log Claude Code in there
  refresh  renew the token in the login machine and read it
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

Show the login machine auth, its token and sign-in end, and the
machines with auth = claude: whether each has the current token.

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
runtime dir) until the login machine runs again: `vmchamp auth claude login`
starts it and hands its login on.

## vmchamp auth claude login

```text
Usage: vmchamp auth claude login

Start the login machine auth (made at first), install Claude Code
there and log it in with your browser. It keeps running.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude login
```

Run it in a terminal: the browser login needs one. Run again when already
logged in, it starts the login machine if it is stopped and hands its login
on. Each start of the login machine (`vmchamp start -m auth`) does the same,
minus the login.

## vmchamp auth claude refresh

```text
Usage: vmchamp auth claude refresh

Start the login machine if stopped, have Claude Code renew the token
and read it. It renews only in the last minutes: mostly a re-read.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude refresh
```

Starts the login machine if it is stopped, runs `claude doctor` there and
saves the token and the sign-in end on the host:

```text
auth  token until 21:46 · sign-in ends Mon 11.01. 13:10
```

Claude Code renews the token only in its last minutes, so before that this
mostly reads it again. Without a login there it says
`not logged in: vmchamp auth claude login`.

## vmchamp auth claude logout

```text
Usage: vmchamp auth claude logout

Log Claude Code out in the login machine. The machines' bridges take
the login out of them; the login machine stays (vmchamp rm -m auth).

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude logout
```

Runs `claude auth logout` in the login machine (it starts it if stopped)
and removes the host's copy; within seconds the bridges take the login out
of the machines with `auth = claude`. `vmchamp rm -m auth` removes the login
machine itself.

Claude Code's logout also asks Anthropic to revoke the login (Claude Code
2.1.326 and newer) and says so when that is not confirmed.

**If a token got out:** a machine only ever has the access token, valid
for at most about 8 hours, never the refresh token. Run
`vmchamp auth claude logout`, and to be sure revoke the login at
<https://claude.ai/settings/claude-code> (or Settings, Account, "Log out of
all devices"). Then `vmchamp auth claude login` again.
