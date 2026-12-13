# vmchamp agent

One Claude Code login for your machines (experimental).

> Experimental. Not supported by Anthropic; may break with a Claude Code
> update. I'm no lawyer, but as I read Anthropic's terms this is OK: your own
> login, your own machines, the unmodified Claude Code.

## Usage

```text
Usage: vmchamp agent COMMAND

Log Claude Code in once, in the login machine agent-login; machines
with agent_login = yes get its access token, never its refresh token.

EXPERIMENTAL:
  Not supported by Anthropic; may break with a Claude Code update.
  I'm no lawyer, but as I read Anthropic's terms this is OK: your own
  login, your own machines, the unmodified Claude Code.

Commands:
  login   start the login machine and log Claude Code in there
  status  show the login machine and until when its login holds
  logout  log Claude Code out there; machines lose the login

Options:
  -h, --help  show this help

Examples:
  vmchamp agent login
  vmchamp setup -m api agent_login=yes
```

Without it, Claude Code in each machine logs in by itself (`/login`), one
browser login per machine. With it you log in once:

1. `vmchamp agent login` makes the login machine `agent-login`, a scratch
   machine (a container when Docker or Podman is there, else a vm) in network
   mode `filtered` with one rule: `allow name/https @claude-code:@https`. It
   installs Claude Code there (Anthropic's installer) and runs `claude auth
   login`: open the URL it shows in your browser and paste the code back.
2. `vmchamp setup -m NAME agent_login=yes` for each machine that should use
   it (off by default; the setup form has it under advanced, `agent login`).
   It applies at once, also to a running machine.

The login machine keeps running; Claude Code there is the only one that logs
in and refreshes the login. vmchamp never talks to Anthropic itself.

### How it works

- The login machine's bridge reads its login every minute, with the refresh
  token left behind in the machine: only the access token, when it expires
  and its scopes leave it. The host keeps that in its runtime dir
  (`$XDG_RUNTIME_DIR/vmchamp/agentlogin/token`, mode 0600; gone after a
  reboot).
- The bridge of each machine with `agent_login = yes` writes it into the
  machine's `~/.claude/.credentials.json` as the machine's user: a new file
  of mode 0600, renamed over the old one, other entries kept (connectors'
  logins). `vmchamp start` does it once before the session, so Claude Code
  starts with a valid login. A new token reaches the machines within seconds;
  Claude Code there takes it without a restart.
- A machine whose Claude Code has a login of its own (a refresh token in its
  credentials file) is left alone: vmchamp never overwrites nor removes it.
- `agent_login = no` takes the login out of the machine again, as does
  `vmchamp agent logout` from every machine.
- When the login nears its end (10 minutes), the login machine's bridge runs
  `claude auth status` there, to have Claude Code refresh it. Whether this is
  needed, and whether it is enough, is not settled yet.

### What it does not do

- It does not log the host's own Claude Code in, nor read the host's
  `~/.claude`.
- No refresh while the login machine is stopped: the machines keep the last
  token until it expires (8 hours). `vmchamp agent status` shows until when.
- The access token in a machine can be read by whatever runs there as its
  user, for up to 8 hours, as with a login of its own.

The bridge's log (`vmchamp logs --bridge`) names a token by a short
fingerprint and its expiry, never the token itself.

### Codex and Antigravity

`vmchamp agent` is for Claude Code only. For the others, log in once in each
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

## vmchamp agent login

```text
Usage: vmchamp agent login

Start the login machine agent-login (made at first), install Claude
Code there and log it in with your browser. It keeps running.

Options:
  -h, --help  show this help

Examples:
  vmchamp agent login
```

Run it in a terminal: the browser login needs one. Run again when already
logged in, it starts the login machine if it is stopped and hands its login
on. Each start of the login machine (`vmchamp start -m agent-login`) does
the same, minus the login.

## vmchamp agent status

```text
Usage: vmchamp agent status

Show the login machine and until when its login holds.

Options:
  -h, --help  show this help

Examples:
  vmchamp agent status
```

Shows the login machine's state and until when the login holds (never the
token).

## vmchamp agent logout

```text
Usage: vmchamp agent logout

Log Claude Code out in the login machine. The machines' bridges take
the login out of them; the login machine stays (vmchamp rm -m agent-login).

Options:
  -h, --help  show this help

Examples:
  vmchamp agent logout
```

Runs `claude auth logout` in the login machine (it starts it if stopped)
and removes the host's copy; within seconds the bridges take the login out
of the machines with `agent_login = yes`. `vmchamp rm -m agent-login`
removes the login machine itself.

Claude Code's logout also asks Anthropic to revoke the login (Claude Code
2.1.326 and newer) and says so when that is not confirmed.

**If a token got out:** a machine only ever has the access token, valid
for at most about 8 hours, never the refresh token. Run
`vmchamp agent logout`, and to be sure revoke the login at
<https://claude.ai/settings/claude-code> (or Settings, Account, "Log out of
all devices"). Then `vmchamp agent login` again.
