# vmchamp auth

Log in once and reuse the login in your machines: one Claude Code login
and one login of OpenAI's Codex CLI
([Codex](#codex-one-login-for-your-machines)), both experimental, and
chosen keys of the vmchamp ssh agent ([ssh](#ssh-the-vmchamp-ssh-agent)).

> Claude Code's part is experimental. May break with a Claude Code update.
> I'm no lawyer: vmchamp hands your own login to your own machines, and only
> the unmodified Claude Code uses it. Anthropic has not explicitly said
> whether this is allowed or not. Use at your own risk.

> Codex's part is experimental. May break with a Codex update. I'm no
> lawyer: vmchamp hands your own login to your own machines, and only the
> unmodified Codex uses it. OpenAI has not explicitly said whether this is
> allowed or not. Use at your own risk. A logout or revoke anywhere ends the
> login in all machines.

## Usage

```text
Usage: vmchamp auth [COMMAND]

Log in once, reuse it in your machines. Without a command, show the status.

EXPERIMENTAL:
  Some commands are marked as experimental. Please read their --help
  carefully before you use them.

Commands:
  claude  reuse one Claude Code login in your machines (experimental)
  codex   reuse one Codex login in your machines (experimental)
  ssh     the vmchamp ssh agent: chosen keys for machines, asks if you want
  add     give a machine the login of a tool: claude, codex, ssh
  rm      take the login of a tool out of a machine

Options:
  -m, --machine NAME|DIR  add, rm: the machine, not the one of this directory
  --confirm               ssh add: ask before each use of the key
  --name NAME             ssh add: name the key; default: its file name
  -h, --help              show this help

Examples:
  vmchamp auth
  vmchamp auth ssh add -m api ~/.ssh/github
```

`vmchamp auth` shows the status of each tool. Claude Code's, as
`vmchamp auth claude status` shows it: the login machine, until when the
token holds, when the sign-in ends and the machines with `auth = claude`
(never the token). Then Codex's, as `vmchamp auth codex status` shows it.
Then the ssh part, as
`vmchamp auth ssh` shows it: the vmchamp ssh agent, its keys and the machines
with `auth = ssh`. Problems come last, each with the command that fixes
it. `vmchamp auth` starts no machine: it shows what the host read and
noted. Only `vmchamp auth claude status` asks Claude Code in the login
machine whether the login is still active (`vmchamp auth codex status`
asks Codex):

```text
claude  logged in · experimental
    login machine  vmchamp-auth · stopped · starts to renew
    claude code    2.1.346 · updated 5h ago
    token          until 21:46 (7h12m left) · renewed 5h ago
    sign-in        until Mon 11.01. (28 days left)

machines
  name  state    login
  api   running  up to date
  web   stopped  at its next start

codex  logged in · experimental
    login machine  vmchamp-auth · stopped · starts to renew
    codex          0.174.0 · updated 5h ago
    token          until Fri 25.12. (10 days left) · renewed 5h ago

machines
  name  state    login
  api   running  up to date

ssh  agent ready · 2 keys loaded · the vmchamp ssh agent, chosen keys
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
    login machine  vmchamp-auth · not made yet

machines
  name  state    login
  api   running  none yet

codex  not logged in · experimental
    login machine  vmchamp-auth · not made yet

ssh  no keys yet · the vmchamp ssh agent, chosen keys

warning: no Claude Code login yet
  vmchamp auth claude login
warning: no Codex login yet
  vmchamp auth codex login
hint: no machine has auth = codex yet
  vmchamp auth add -m NAME codex
hint: no machine has a key of the vmchamp ssh agent yet
  vmchamp auth ssh add -m NAME ~/.ssh/KEY
```

The header says `logged in` (green), `not logged in` (yellow) or
`sign-in ended` (red, with an `error:` naming `vmchamp auth claude login`):
at the sign-in end, or before it once
[`vmchamp auth claude status`](#vmchamp-auth-claude-status) found that the
session was ended at Anthropic.
`login not readable` (red, with an `error:`) means the login file was
refused as it is (a symlink, not a regular file of yours): nothing is
handed on.

Without it, Claude Code in each machine logs in by itself (`/login`), one
browser login per machine. With it you log in once:

1. `vmchamp auth claude login` makes the login machine `vmchamp-auth`
   (a container when Docker or Podman is there, else a small vm: 1
   CPU, 1 GiB) with the feature `mise`, without sudo, in network mode
   `filtered` with one rule: `allow name/https @claude-code:@https`. It
   installs Claude Code there with mise (below) and runs `claude auth
   login`: open the URL it shows in your browser and paste the code back.
   The login machine belongs to vmchamp: no project or scratch machine
   can have its name, and your commands refuse it (`start`, `stop`,
   `setup`, `filter`, `mounts`, `features`, `auth add`, `fork`, `move`,
   `rm`); it has no ssh entry and `vmchamp ls` does not list it.
   `vmchamp auth` and `vmchamp self status --verbose` show it, `vmchamp
   logs --auth` its logs. Only vmchamp starts and stops it.
   Then it stops the login machine.
2. `vmchamp auth add -m NAME claude` for each machine that should use it
   (none by default; it sets the setting `auth`, the row `logins` of
   the setup form). It applies at once, also to a running machine.
3. Install Claude Code in that machine yourself, in the way you like
   ([Anthropic's page](https://code.claude.com/docs/en/setup)): vmchamp hands
   over only the login. With the feature `mise`, for example, `mise use -g
   claude-code@latest`; with `nix`, `devbox global add claude-code`. Where it
   is missing, `auth add` (or the start that first hands the login over) says
   so once, and bash in the machine does when you type `claude`.

Claude Code in the login machine is the only one that logs in and refreshes
the login, and the only one that keeps it; vmchamp never talks to Anthropic
itself. The login machine runs only while it is needed: a few minutes
around each renewal of the token (below), for `vmchamp auth claude
login`, `status`, `refresh` and `logout`. It is stopped the rest of the time;
`vmchamp auth` says so (`auth · stopped · starts to renew`). It has no sudo:
it holds the refresh token and needs root for nothing. Only one command or
renewal uses the login machine at a time: `login`, `refresh`, `status` and
`logout` wait up to 3 minutes for another, then say
`the login machine is in use`.

A login machine that is a container needs its engine. When that engine is
not running (on a Mac OrbStack quit, say, while Docker Desktop runs), the
login still holds in your machines until its token ends, but nothing renews
it: `vmchamp auth` shows `vmchamp-auth · on OrbStack · not running` with the
command that starts it, and `login`, `refresh` and `logout` stop with the
same. `gone` means that the engine runs and the login machine was removed:
`vmchamp auth claude login` makes it again, without a new browser login while
the old one holds.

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
while it runs, the rules of the login machine get
`allow name/https @mise:@https` and `allow name/https @github:@https`, both
with the note `# vmchamp auth: while installing Claude Code`; they go right
after, also when it fails, and a start of the login machine takes out any a
crash left.
Why not for good: the login machine holds the refresh token, and GitHub
takes uploads. Rules of your own are never touched.

### How it works

- The login is kept only by Claude Code, in the home of the login machine:
  its `~/.claude/.credentials.json`. Like the home of every machine, that home
  is a directory on your disk (below `~/.local/share/vmchamp/home/`), so
  the file is there also while the login machine is stopped.
- vmchamp reads the access token from that file to hand it to your
  machines: the access token, when it expires and its scopes, and what the
  login is, no secret (the plan, the rate limit tier, the IDs of the account
  and the organisation), never the refresh token. It keeps no copy: not in a
  file of its own, and in memory only for the hand-over. A machine writes
  its own home, so vmchamp reads the file with care: no symlink below the
  home is followed, and only a regular file of yours of at most 1 MiB is
  read.
- vmchamp in each machine with `auth = claude` writes the token into
  `~/.claude/.credentials.json` of the machine as the machine user: a new file
  of mode 0600, renamed over the old one, other entries kept (the logins
  of connectors). The host never writes into a home.
- `vmchamp start` looks in the machine before the session: any token but the
  current one of the login machine is replaced by it, so Claude Code starts
  with a valid login; the login machine is started for that only when its
  own token has expired too (below).
- While a machine runs, its bridge looks every 10 seconds at the file
  of the login machine and every minute into the machine, and hands a new token
  on within seconds; Claude Code there takes it without a restart.
- A machine whose Claude Code has a login of its own (a refresh token in its
  credentials file) is left alone: vmchamp never overwrites nor removes it.
- `vmchamp auth rm claude` (or `vmchamp setup auth=none`) takes the login
  out of the machine again, as does
  `vmchamp auth claude logout` from every machine.
- What vmchamp notes, without a secret: per machine the fingerprint and
  expiry of the token it has (for `vmchamp auth`), and the version of
  Claude Code in the login machine with its last update, in
  `~/.local/share/vmchamp/auth/`; a renewal that fails, in the runtime dir.
  A reboot of the host changes nothing: there is no login to read again.
- Whether the login is still active, only Claude Code in the login machine
  is asked, and only by `vmchamp auth claude status`, which starts the
  login machine for it: one tiny request to the smallest model, about 600
  tokens of your plan. vmchamp never runs anything in your machines to find
  out. When Claude Code there says the login is expired or revoked, the
  host notes that it ended (`claude-ended`: when, and the fingerprint of
  the token, never the token), the bridges take the token out of the
  machines as after a logout, and the status shows an `error:` that names
  `vmchamp auth claude login` (the start of a machine warns).

### Refresh

A token holds about 8 hours. Claude Code renews it only in its last
minutes: `claude doctor` renews it when 5 minutes or less are left or it has
expired, `claude auth status` never does, and an idle running `claude` did
not either (tried with Claude Code 2.1.346). So a renewal cannot be done
hours ahead, and the login machine need not run in between:

- The bridges of the running machines with `auth = claude` watch the
  expiry of the token in the login machine. 10 minutes before it, one of them
  (a lock picks one) starts the login machine, so it is up in time, and
  updates Claude Code there if that is due. In the last 4 minutes of the
  token it runs `claude doctor` there, puts the new token into every
  running machine with `auth = claude` and stops the login machine again. A
  machine it did not reach gets the token from its own bridge within
  seconds.
- A start or a renewal that fails is tried again every 20 seconds, after 2
  minutes every minute, the login machine left up, also after the token has
  expired (after 30 minutes of failing, every 5 minutes): the sign-in holds for weeks, so the first try
  that works brings a new token to every machine, and only then the login
  machine stops. Meanwhile `vmchamp auth` says what fails, since when, and
  names `vmchamp auth claude refresh`.
- No machine with `auth = claude` running: nothing happens, the token may
  expire. The next `vmchamp start` of such a machine, with the token
  in the login machine expired or in its last 4 minutes, starts the login
  machine, has it renew the login first (so Claude Code in the machine
  starts with a valid one) and stops it again: that start takes a few
  seconds longer. `vmchamp auth claude refresh` does the same by hand.

### When the sign-in ends

The login itself (its refresh token) ends about a month after
`vmchamp auth claude login`; `vmchamp auth` shows when. The start of a machine
says so from 3 days before. Then run `vmchamp auth claude login` again on
the host: never `/login` inside a machine, which gives the machine a login
of its own that vmchamp then leaves alone.

A session ended at Anthropic ends that one login before its date. vmchamp
does not see that by itself: Claude Code in the machines then fails to
authenticate, and `vmchamp auth claude status` asks and says so.

### When Claude Code asks for a login all the same

`vmchamp auth claude status` names what is wrong with each machine and the
command for it, and shows the last events of the login (handed over,
renewed, changed in the machine, refused). What you may see in the machine
(Claude Code 2.1.354):

| Claude Code shows | why | what to do |
|---|---|---|
| `Select login method` at its first start | it started before a valid token was there, and does not look again | quit it (Ctrl+C twice) and start `claude` again; do not log in there |
| `Not logged in · run /login` | the same, not its first start | just send a message: it reads the new token |
| `Please run /login · API Error: 401` | the token expired, for example while the PC slept; the renewal takes up to a minute | send the message again; no restart needed |
| the same, again and again | the sign-in was ended | `vmchamp auth claude status` |
| `Unable to connect to Anthropic services` | network mode `filtered` without the rule | `vmchamp filter add -m NAME allow name/https @claude-code:@https` |

A theme, security notes and `Trust this folder?` at the first start are no
login. A `/login` in the machine works too, but gives it a login of its own,
which vmchamp leaves alone from then on; `claude auth logout` in the machine
ends that one, and within a minute it has the login of `vmchamp auth` again.

Claude Code reads its login below `~/.claude`. With `CLAUDE_CONFIG_DIR` set in
the machine it looks elsewhere, and `ANTHROPIC_API_KEY` goes before any login.

### What it does not do

- It does not log the host's own Claude Code in, nor read the host's
  `~/.claude`.
- It keeps no copy of the token on the host: the login is in the home of
  the login machine, the access token also in the machines that use it.
- No renewal while no machine with `auth = claude` runs: the token
  expires, and the next start of such a machine renews it first.
- Do not work in the login machine: whoever used it last stops it, also
  while you are in it.
- `vmchamp self repair` removes the login machine with its home and the
  login in it (after a question, no by default), but logs nothing out: run `vmchamp auth claude logout`
  first, which also takes the login out of your machines. After it
  `vmchamp auth` shows `not logged in`.
- The access token in a machine can be read by whatever runs there as its
  user, for up to 8 hours, as with a login of its own. The home of
  the login machine, with the refresh token, can be read by whatever runs on the host
  as you, as the home of a machine with a login of its own can.

The bridge log (`vmchamp logs --bridge`) names a token by a short
fingerprint and its expiry, never the token itself.

### Codex: one login for your machines

The same for OpenAI's Codex CLI, with a ChatGPT login, in the same login
machine `vmchamp-auth`:

1. `vmchamp auth codex login` makes or starts the login machine, adds the
   rule `allow name/https @codex:@https` to it, installs Codex there with
   mise (`MISE_MINIMUM_RELEASE_AGE=7d mise use -g codex@latest`: the newest
   release that is at least 7 days old, from OpenAI's GitHub releases with
   their checksums; `@mise` and `@github` are open only while mise runs,
   as for Claude Code) and runs `codex login --device-auth`: open the URL
   it shows in your browser and enter the code there. ChatGPT may need
   "device code login" allowed in its security settings. Then it stops the
   login machine.
2. `vmchamp auth add -m NAME codex` for each machine that should use it.
   It applies at once, also to a running machine. Codex itself you install
   in the machine as you like.

How it works:

- The login is kept only by Codex, in the home of the login machine: its
  `~/.codex/auth.json`, with the refresh token. Codex there is the only
  one that logs in, refreshes and logs out; vmchamp never talks to OpenAI
  itself.
- vmchamp reads the access token, the id token and the account id from that
  file, with the same care as Claude Code's, never the refresh token, and
  keeps no copy: not in a file of its own, and in memory only for the
  hand-over.
- vmchamp in each machine with `auth = codex` writes `~/.codex/auth.json`
  as the machine user: a new file of mode 0600, renamed over the old one,
  with `auth_mode` `chatgptAuthTokens` and an empty refresh token. With
  that mode Codex in the machine never tries to refresh, and a
  `codex logout` there only deletes the file (the bridge puts it back).
  `CODEX_HOME` is not set by vmchamp.
- A machine whose Codex has a login of its own is left alone: vmchamp never
  overwrites nor removes it. A file counts as written by vmchamp only with
  that mode, an empty refresh token and no API key; anything else (a
  ChatGPT login of the machine, an API key, a file vmchamp cannot read) is
  a login of its own.
- `vmchamp start` hands the login on before the session; while a machine
  runs, its bridge looks every 10 seconds at the file of the login machine
  and every minute into the machine, and hands a new token on within
  seconds. `vmchamp auth rm codex` (or `vmchamp setup auth=none`) takes the
  file out again, as a logout does from every machine.
- A token holds 10 days, and Codex renews it at any time without a model
  request (vmchamp asks `codex app-server` in the login machine for it).
  vmchamp has it renewed about once a day, so that the login machine may
  stay off for days: whenever the login machine is up anyway (a renewal of
  Claude Code's token, `vmchamp auth claude login`, `refresh` or
  `status`, `vmchamp auth codex status`) and the token is older than 20
  hours, in that same start; by a start of its own when the token is older
  than 26 hours, and only while a machine with `auth = codex` runs (its
  bridge does it) or when one starts; and whatever its age when less than
  2 days of it are left. `vmchamp auth codex refresh` renews it now. A
  renewal that fails is tried again after 15 minutes; after an hour of
  failing, once an hour. Each try by a bridge is a start of the login
  machine, and the token holds for days. Between two starts of the login
  machine for a renewal there are at least 15 minutes, also after one that
  worked. Only the start of a machine whose token has expired does not wait
  for that. During the wait after a failure nothing tries: not a start, not
  a renewal in the same start. A start with an expired token then warns and
  names `vmchamp auth codex refresh`, which always tries at once. A reboot
  of the host ends the wait. `vmchamp auth` says what fails, since when and
  how often it is tried again.
- Codex in the login machine is updated as Claude Code is: when the login
  machine is up anyway and the last update is a day or more ago.
- Whether the login is still active, only Codex in the login machine is
  asked, by `vmchamp auth codex status`: it reads the rate limits of your
  plan, no model request. When OpenAI refuses the login (a 401), or a
  renewal fails because the login was ended, the host notes that it ended
  (`codex-ended`: when, and the fingerprint of the token, never the token),
  the bridges take the file out of the machines, and the status shows an
  `error:` that names `vmchamp auth codex login`.

In network mode `filtered` a machine that gets the login needs only the
group `@codex-run` (`chatgpt.com`, `api.openai.com`: the model, no
sign-in): `vmchamp filter add -m NAME allow name/https @codex-run:@https`.
`vmchamp auth add codex` shows that command when the machine has neither
`@codex-run` nor `@codex`; it never adds the rule itself. Only the login
machine has the full `@codex`, with `auth.openai.com` for the sign-in, the
refresh and the logout.

What to know:

- A logout or revoke anywhere ends the login in all machines:
  `vmchamp auth codex logout`, a logout of that session at OpenAI, or a
  program in a machine that revokes the token it has (in network mode
  `filtered` with `@codex-run` only, the machine does not reach the
  endpoint for that). Then log in again with `vmchamp auth codex login`.
- The access token in a machine can be read by whatever runs there as its
  user, and stays valid for up to 10 days: `vmchamp auth rm codex` deletes
  the file, but cannot take back a token that was copied. Only
  `vmchamp auth codex logout` ends it, for all machines at once.
- Never copy the home of the login machine, nor restore it from a backup:
  Codex's refresh tokens are used once and replaced, and an old one ends
  the login.
- `vmchamp self repair` removes the login machine with its home and both
  logins in it (after a question), but logs nothing out: run `vmchamp auth codex logout`
  first.
- The file mode `chatgptAuthTokens` and `codex app-server` are
  experimental in Codex (tried with Codex 0.174.0): the part most likely to
  break with a Codex update.

### Codex and Antigravity

In network mode `filtered`, the groups `@codex` and `@antigravity` allow
what each needs (`vmchamp filter groups`):
`vmchamp filter add allow name/https @codex:@https`. Neither has its
telemetry. Codex's installer falls back to GitHub (`@github`); Antigravity's
downloads come from `storage.googleapis.com`, which serves anyone's buckets,
so it is not in the group: allow it only while you install or update.
A machine that gets its Codex login from `vmchamp auth codex` needs only
`@codex-run`.

### ssh: the vmchamp ssh agent

A machine with `auth = ssh` gets only the keys you give it, and asks you
before each use of those you add with `--confirm`:

```sh
vmchamp auth ssh add -m api ~/.ssh/github            # api may use it
vmchamp auth ssh add -m api --confirm ~/.ssh/signing # asks each time
```

- **The vmchamp ssh agent.** An OpenSSH `ssh-agent` that vmchamp runs itself, one per
  setup, its socket in the runtime dir
  (`/run/user/UID/vmchamp/auth/ssh/agent.sock`; a setup with its own
  `VMCHAMP_DIR`: `…/vmchamp/setup-ID/auth/ssh/`). `ssh-add` loads a key
  into it and asks for the passphrase itself; vmchamp never reads a private
  key. The agent holds the keys in memory only: after a reboot they are
  gone, and the next `vmchamp start` of a machine that has them loads them
  again, first thing (`ssh-add` asks for passphrases then). A key that does
  not load stops the start with an error naming `vmchamp auth ssh load`;
  so does one with a passphrase without a terminal to ask on. No lifetime: a key stays until a reboot,
  `vmchamp auth ssh unload`, or until `vmchamp auth ssh rm` takes it from
  the last machine that has it. `vmchamp rm` of a machine does the same
  for the keys that no other machine has: it forgets and unloads them (the
  key files stay). `vmchamp auth ssh rm KEY` also forgets a key that no
  machine has.
- **What vmchamp records** of a key, in `~/.config/vmchamp/ssh-keys/NAME.toml`:
  its name, the path of the private key and the SHA256 fingerprint of its
  `.pub` (no secret). A key file whose key is not that one any more is not
  loaded (`refused` in the status). Keys in a folder a machine has (a
  project dir, a mount, the vmchamp data) or with a dir on their way others
  may write to are refused: a machine could swap them.
- **What the machine sees.** Each machine gets its own socket
  (`…/auth/ssh/m-NAME.sock`), served by its bridge on the host: a filter
  in front of the vmchamp ssh agent. It lists only the keys of the machine (setting
  `ssh_keys`, by their names), signs only with them and refuses all else
  (adding, removing, locking keys). The ssh entry of the machine forwards it
  (`ForwardAgent "<socket>"`), from its next start; the entries for
  editors (`vmchamp-open`) and for root never. Agent forwarding needs
  OpenSSH 8.2 on the host.
- **Confirm.** For a key with `:confirm` (`ssh_keys = ["signing:confirm"]`)
  each use waits for you, at most 2 minutes, then it is denied. The host
  shows a notification each time: `api · sign a git commit or tag with
  signing`, or `api · log in as git@github.com with signing` (the host
  named by the checked session binding of the machine and your `known_hosts`),
  and `allow with: vmchamp-confirm cloud-fox`. Those two code words typed
  in the machine allow that one use; two wrong tries deny it. A machine
  has one question open at a time: a second use waits for the first, and a
  new question replaces one whose command you ended. Four wrong codes
  within an hour lock the machine out of its keys with confirm for a
  minute, twice as long each time it happens again, up to an hour: every
  use is then refused without a question, and no code is taken (in the
  machine: `too many wrong codes: locked`). The host says so once per
  lockout, in a notification that is not urgent (`api · keys with confirm
  locked`, `4 wrong codes · locked for 1m until 14:32:10`) and in
  `vmchamp logs --bridge`. A code that allows a use starts the count
  over, and so does a day without a lockout. A command you run again
  after a denied question is asked about at once; after two questions in
  a row that were not allowed the next one comes not before 5 seconds
  after the last, later each time, up to 2 minutes, and an allowed one
  ends that. The notification of a question is urgent and stays until the
  question is over; vmchamp then takes it away. Without a desktop (over ssh)
  the notice comes as OSC 777 in your terminal, which knows no urgency and
  no end. Where neither reaches you, the use is denied at once (a line in
  the bridge log says so).
  The command that asked blocks its terminal meanwhile. In the same
  terminal: end it with Ctrl-C, type the words, and run it again within
  2 minutes: the answer then counts once for the next use of the same
  kind with that key, without a new question.
  The machine never sees the words before you type them. Never through
  the terminal alone: whatever runs in the machine writes to it too.
- **git signing** works through it: `git config gpg.format ssh`,
  `git config user.signingkey "key::$(ssh-add -L | grep ' signing$')"`
  (the agent in the machine lists each key with its name) and
  `git config commit.gpgsign true` in the machine (vmchamp writes no git
  config); git asks the agent, and a `:confirm` key asks you per commit.

The bridge log (`vmchamp logs --bridge`) has a line per use:
`ssh agent: sign a git commit or tag with signing · signed` (never data).
While a machine may use a key, whatever runs in it as its user can sign
with it: log in where the key may, push where it may push. It cannot read
or copy the key. For machines you trust less, use `--confirm`, and keys
that may do little (a deploy key, a signing key). Keys that are no files
(the agent of a password manager, a hardware key) are not supported yet.

## vmchamp auth add

```text
Usage: vmchamp auth add [-m NAME|DIR] TOOL...

Give a machine the login of a tool: claude and codex at once if it runs,
ssh from the next vmchamp start.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp auth add claude
  vmchamp auth add -m api codex ssh
```

It adds the tools to the setting `auth` of the machine. `claude` and
`codex`: a running machine has the login when the command returns, no
restart; an expired token is renewed first, which takes some seconds longer.
`ssh`: the next
`vmchamp start` writes the agent into the ssh entry of the machine, no restart
([ssh](#ssh-the-vmchamp-ssh-agent)); without keys it hints at
`vmchamp auth ssh add`. In network mode `filtered` without a rule for
`@claude-code` it shows the command that adds one (it never adds it itself):
`vmchamp filter add -m NAME allow name/https @claude-code:@https`. Without a
login in the login machine it warns
`claude: no login yet: vmchamp auth claude login` (or that the sign-in
ended), and so do the row `logins` of the setup form and the start of the machine; the
setting is saved anyway, and the machine gets the login once there is one.
For `codex` the same with `@codex-run` (a rule for `@codex` will do too)
and `codex: no login yet: vmchamp auth codex login`.

## vmchamp auth rm

```text
Usage: vmchamp auth rm [-m NAME|DIR] TOOL...

Take the login of a tool out of a machine: claude and codex within seconds
(a login of its own stays), the ssh keys at once.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp auth rm claude
  vmchamp auth rm -m api ssh
```

It takes the tools out of the setting `auth`. `claude` and `codex`: within
seconds the
bridge takes the login out of the machine; a login of its own
stays. `ssh`: the machine loses its keys at once; the next `vmchamp start`
writes the ssh entry without the agent. Its list of keys (setting
`ssh_keys`) stays, and the keys stay loaded: `vmchamp auth add ssh` gives
them back as they were. `vmchamp auth ssh rm KEY` takes one away for good.

## vmchamp auth ssh

```text
Usage: vmchamp auth ssh [COMMAND]

Give machines chosen ssh keys through the vmchamp ssh agent. Keys added
with --confirm ask you before each use. Without a command, show the status.

Commands:
  status  show the vmchamp ssh agent, its keys and the machines that use them
  add     give the project machine a key: auth ssh add ~/.ssh/KEY
  rm      take a key from the project machine
  load    load every key into the vmchamp ssh agent (after a reboot)
  unload  take every key out of the vmchamp ssh agent now

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh add -m api ~/.ssh/github
  vmchamp auth ssh
```

Without a command, `status`. `vmchamp auth ssh --help` and the help of each
command say the rest; [ssh](#ssh-the-vmchamp-ssh-agent) how it works.

## vmchamp auth ssh status

```text
Usage: vmchamp auth ssh status

Show the vmchamp ssh agent, its keys and whether they are loaded.
List the machines with auth = ssh and their keys.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh status
```

## vmchamp auth ssh add

```text
Usage: vmchamp auth ssh add [-m NAME|DIR] [--confirm] [--name NAME] FILE

Give the project machine the private key FILE (.pub beside it):
ssh-add loads it into the vmchamp ssh agent; vmchamp keeps no secret.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  --confirm               ask before each use of the key
  --name NAME             name the key; default: its file name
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
another `--name`); the same key under another name too. The machine needs
settings (start it once); `auth ssh add` sets `auth = ssh` for it. Adding
the same key again with or without `--confirm` switches the question on or
off, at once. A key that does not load (a wrong passphrase, no terminal) is
added anyway, with a warning that names `vmchamp auth ssh load`.

## vmchamp auth ssh rm

```text
Usage: vmchamp auth ssh rm [-m NAME|DIR] KEY

Take the key KEY from the project machine, at once. vmchamp forgets and
unloads a key that no machine has any more.

Options:
  -m, --machine NAME|DIR  the machine, not the one of this directory
  -h, --help              show this help

Examples:
  vmchamp auth ssh rm github
```

## vmchamp auth ssh load

```text
Usage: vmchamp auth ssh load

Load every recorded key into the vmchamp ssh agent, e.g. after a reboot.
ssh-add asks for passphrases. A start loads the keys of its machine itself.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh load
```

## vmchamp auth ssh unload

```text
Usage: vmchamp auth ssh unload

Take every key out of the vmchamp ssh agent now; what machines have
stays recorded. The next start or auth ssh load loads them again.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth ssh unload
```

## vmchamp auth claude

```text
Usage: vmchamp auth claude COMMAND

Log Claude Code in once, in the login machine vmchamp-auth; machines
with auth = claude get its access token, never its refresh token.

EXPERIMENTAL:
  May break with a Claude Code update. I'm no lawyer: vmchamp hands your own
  login to your own machines, and only the unmodified Claude Code uses it.
  Anthropic has not explicitly said whether this is allowed or not. Use at
  your own risk.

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

Show the login, its token, sign-in end and the machines with auth = claude.
Sends one tiny request (about 600 tokens) that counts against your plan.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude status
```

Claude Code's part of `vmchamp auth` above. The login, until when its token
holds and when the sign-in ends are read from the home of the login machine,
also while it is stopped. For each machine with `auth = claude`: whether it
is running, and what it has (column `login`): `up to date` (the current
token), `update pending` (running with another one: its bridge hands the
current one on), `at its next start` (stopped), `none yet`, `old token`
(it has a token, but there is no login any more), or `own login`
(a login of its own, left alone). vmchamp notes that when a machine gets a
token, and its bridge when it looks into the machine
(`~/.local/share/vmchamp/auth/claude-machines/`: the fingerprint of the token
and its expiry, never the token), so the status asks none of your machines. A
stopped machine keeps the last token it got; its start replaces one that
does not hold any more.

It asks Claude Code in the login machine whether the login is still
active, and starts the login machine for that (stopped again after), with
or without a terminal: one tiny request to the smallest model, about 600
tokens of your plan. Without a login, or after the sign-in end, it asks
nothing and starts nothing. A session ended at Anthropic ends that one login; the
status then says so, and the bridges take the dead token out of the
machines:

```text
claude  sign-in ended · experimental
    login machine  vmchamp-auth · stopped
    claude code    2.1.346 · updated 5h ago
    sign-in        ended · found Mon 14.12. 18:02

machines
  name  state    login
  api   running  none yet
  web   stopped  old token

error: the Claude sign-in ended · Claude Code says expired or revoked · found just now
  vmchamp auth claude login
```

It stays so until `vmchamp auth claude login` (or `logout`), also once
Claude Code has emptied its login file. When Claude Code gives no answer
(no network, a limit reached), nothing changes and a warning says so.

## vmchamp auth claude login

```text
Usage: vmchamp auth claude login

Log Claude Code in with your browser, in the login machine vmchamp-auth.
vmchamp makes it the first time, stops it after, starts it only to renew.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude login
```

Run it in a terminal: the browser login needs one. Without a terminal it
makes the login machine and installs Claude Code, then stops with
`no terminal for the browser login`. The running machines with
`auth = claude` get the token at once. Run again when already logged in, it
starts the login machine, sees that it is logged in and stops it; it needs
no terminal then. If the token has expired, it renews it first; if that is
refused, the sign-in has ended and the browser login follows.
A login machine made by an older vmchamp is stopped after its next use and
replaced without a question at its next start when it is outdated; its
home, with the login, stays.

## vmchamp auth claude refresh

```text
Usage: vmchamp auth claude refresh

Renew the token: start the login machine, have Claude Code renew it, hand
it to the running machines. Claude Code renews only in the last minutes.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude refresh
```

Starts the login machine, runs `claude doctor` there, puts the token into
the running machines with `auth = claude` and stops the login machine
again:

```text
auth  token until 21:46 · sign-in ends Mon 11.01. 13:10
```

Claude Code renews the token only in its last minutes, so before that the
token stays as it is. Without a login there it says
`not logged in: vmchamp auth claude login`.

## vmchamp auth claude logout

```text
Usage: vmchamp auth claude logout

Log Claude Code out in the login machine. The bridges of the machines take
the login out of them; the login machine stays, stopped (self repair).

Options:
  -h, --help  show this help

Examples:
  vmchamp auth claude logout
```

Runs `claude auth logout` in the login machine (started for it, stopped
after), which removes the login from its home; within seconds the bridges
take the login out of the running machines with `auth = claude`, the bridge of a stopped
one at its next start. `vmchamp self repair` removes the login
machine itself.

Claude Code's logout also asks Anthropic to revoke the login (Claude Code
2.1.326 and newer) and says so when that is not confirmed.

**If a token got out:** a machine only ever has the access token, valid
for at most about 8 hours, never the refresh token. Run
`vmchamp auth claude logout`, and to be sure revoke the login at
<https://claude.ai/settings/claude-code> (or Settings, Account, "Log out of
all devices"; `vmchamp auth claude status` then says `sign-in ended`). Then
`vmchamp auth claude login` again.

## vmchamp auth codex

```text
Usage: vmchamp auth codex COMMAND

Log Codex in once, in the login machine vmchamp-auth; machines with
auth = codex get its access token, never its refresh token.

EXPERIMENTAL:
  May break with a Codex update. I'm no lawyer: vmchamp hands your own login
  to your own machines, and only the unmodified Codex uses it. OpenAI has not
  explicitly said whether this is allowed or not. Use at your own risk.
  A logout or revoke anywhere ends the login in all machines.

Commands:
  status   show the login, its token and the machines that get it
  login    log Codex in, in the login machine (made at first)
  refresh  start the login machine, renew the token there, stop it
  logout   log Codex out there; ends the login in all machines

Options:
  -h, --help  show this help

Examples:
  vmchamp auth codex login
  vmchamp auth add -m api codex
```

See [Codex: one login for your machines](#codex-one-login-for-your-machines).

## vmchamp auth codex status

```text
Usage: vmchamp auth codex status

Show the login, its token and the machines with auth = codex. Asks Codex
whether the login is active: no model request, nothing of your plan.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth codex status
```

Codex's part of `vmchamp auth` above. The login and until when its token
holds are read from the home of the login machine, also while it is
stopped; `renewed` is when the token was issued. For each machine with
`auth = codex`: whether it is running, and what it has (column `login`),
as for [claude](#vmchamp-auth-claude-status).

First it starts the login machine (stopped again after, unless it ran
already) and asks Codex there whether the login is still active: Codex
reads the rate limits of your plan, which is no model request and uses
nothing of your plan. Without a login it asks nothing and starts nothing.
While the login machine is up, a renewal that is due is done too. When
OpenAI refuses the login:

```text
codex  login ended · experimental
    login machine  vmchamp-auth · stopped
    codex          0.174.0 · updated 5h ago
    login          ended · found Tue 15.12. 14:02

error: the Codex login was ended · Codex says OpenAI refuses it · found just now
  vmchamp auth codex login
```

It stays so until `vmchamp auth codex login` (or `logout`). When Codex
gives no answer (no network), nothing changes and a warning says so.

## vmchamp auth codex login

```text
Usage: vmchamp auth codex login

Log Codex in with a device code, in the login machine vmchamp-auth.
vmchamp makes it the first time, stops it after, starts it only to renew.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth codex login
```

Run it in a terminal: the login needs one. Without a terminal it makes the
login machine and installs Codex, then stops with
`no terminal for the login`. Codex shows a URL and a code: open the URL in
your browser and enter the code there (ChatGPT may need "device code login"
allowed in its security settings). The running machines with
`auth = codex` get the token at once. Run again when already logged in, it
starts the login machine, sees that it is logged in and stops it; it needs
no terminal then.
It works with a ChatGPT login only: an API key in the login machine is
nothing vmchamp hands on.

## vmchamp auth codex refresh

```text
Usage: vmchamp auth codex refresh

Renew the token now in the login machine and hand it to the running
machines. vmchamp does so about once a day by itself.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth codex refresh
```

Starts the login machine, has Codex there renew its login now (whatever
the age of the token), puts the new token into the running machines with
`auth = codex` and stops the login machine again:

```text
auth  renewed · token until Fri 25.12. 13:10 · handed on to api
```

Without a login there it says `not logged in: vmchamp auth codex login`.

## vmchamp auth codex logout

```text
Usage: vmchamp auth codex logout

Log Codex out in the login machine. OpenAI then refuses the tokens of all
machines at once; their bridges take the login out.

Options:
  -h, --help  show this help

Examples:
  vmchamp auth codex logout
```

Runs `codex logout` in the login machine (started for it, stopped after),
which revokes the login at OpenAI and deletes it from its home. OpenAI then
refuses the tokens the machines have at once; within seconds the bridges
take the login files out of the running machines with `auth = codex`, the
bridge of a stopped one at its next start. `vmchamp self repair` removes
the login machine itself.

**If a token got out:** a machine only ever has the access token, never
the refresh token, but that token holds for up to 10 days. Run
`vmchamp auth codex logout`, then `vmchamp auth codex login` again.
