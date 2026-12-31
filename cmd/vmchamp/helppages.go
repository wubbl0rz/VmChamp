package main

// Help pages of all commands and subcommands (vmchamp X --help). The
// Usage blocks in guide/ are these pages (TestGuideUsage; -update
// rewrites them).
//
// A new subcommand needs: its page in pages, its line in its parent's
// cmds and descs, and its section in guide/<command>.md.

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

type page struct {
	usage []string  // the usage lines, after "vmchamp "
	about string    // one or two short sentences
	extra [2]string // a syntax block before the options: title, lines
	cmds  []string  // the subcommands, in order: the words after the page's name
	descs []string  // each subcommand's line, as cmds
	// opts: option and description; -h, --help is appended. nil: taken
	// from the flag set (commandHelp).
	opts     [][2]string
	examples []string // whole command lines
}

var filterSubOrder = []string{"add", "rm", "test", "groups"}

var groupsSubOrder = []string{"show"}

func subDescs(names []string, descs map[string]string) []string {
	var out []string
	for _, n := range names {
		out = append(out, descs[n])
	}
	return out
}

// pages are the help pages, by the command's words. Style: an imperative
// description of one or two short sentences, one-line lowercase options,
// UPPERCASE placeholders, 1–3 examples (TestHelpPages holds the size).
var pages = map[string]page{
	"filter": {
		usage: []string{
			"filter [options]",
			"filter COMMAND [options] ...",
		},
		about: `Open the filter view: the rules of mode filtered and what they
blocked. Without a terminal, print the rules (blocks: unattended blocked).`,
		cmds:  filterSubOrder,
		descs: subDescs(filterSubOrder, filterSubDescs),
		opts: [][2]string{
			{"--verbose", "list rules with each shared host, also in a terminal"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp filter add allow name/https github.com:@https",
		},
	},
	"filter add": {
		usage: []string{"filter add [options] RULE"},
		about: `Add a network rule, last by default. To pick from what was
blocked: vmchamp filter.`,
		extra: [2]string{"RULE:", `  allow|deny ip/tcp|ip/udp|ip/icmp NET|@GROUP|NAME:PORTS
  allow|deny name/https|name/http NAME|*.NAME|*|@GROUP:PORTS`},
		opts: [][2]string{
			{"--top", "insert as the first rule"},
			{"--at N", "insert as rule N"},
			{"--note TEXT", "add TEXT as a comment"},
			{"--verbose", "list the shared hosts the rule opens"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp filter add allow name/https registry.npmjs.org:@https",
			`vmchamp filter add --note "build box" allow ip/tcp 1.2.3.4/32:22`,
		},
	},
	"filter rm": {
		usage: []string{"filter rm [-m NAME|DIR] N | RULE"},
		about: `Remove rule N or every rule with the text RULE.
Without an argument, in a terminal, pick one in the filter view.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp filter rm 2",
			"vmchamp filter rm allow name/https github.com:@https",
		},
	},
	"filter test": {
		usage: []string{"filter test [options] TARGET"},
		about: `Show which rule decides a connection to TARGET: a URL, NAME:PORT or
ADDRESS:PORT. Exit 0 allowed, 1 denied, 2 error or depends on the address.`,
		opts: [][2]string{
			{"--udp", "test a udp connection, not tcp"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp filter test https://pypi.org/simple",
			"vmchamp filter test github.com:22",
			"vmchamp filter test --udp 8.8.8.8:53",
		},
	},
	"filter groups": {
		usage: []string{
			"filter groups",
			"filter groups show [options] @GROUP",
		},
		about: `List the groups network rules can use, shared by all projects.
In a terminal, open the filter view to add or edit your own.`,
		cmds:  groupsSubOrder,
		descs: subDescs(groupsSubOrder, groupsSubDescs),
		examples: []string{
			"vmchamp filter groups",
			"vmchamp filter groups show @debian",
		},
	},
	"filter groups show": {
		usage: []string{"filter groups show [options] @GROUP"},
		about: `Show a group: its entries, content, origin and the rules that use it.
A name group also shows the addresses the DNS of the machine gave lately.`,
		opts: [][2]string{
			{"--verbose", "list every network, address and name, with times"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp filter groups show @debian",
			"vmchamp filter groups show --verbose @private",
		},
	},
	"start": {
		usage: []string{"start [options] [KEY=VALUE...] [-- COMMAND [ARG...]]"},
		about: `Start the project machine and connect with ssh in /work, or run COMMAND
there. A new one asks its settings, or takes the KEY=VALUE of setup.`,
		opts: [][2]string{
			{"-d, --detach", "start it, no ssh session (needed without a terminal)"},
			{"-t, --tty", "with -- COMMAND: give it a terminal (an editor, top)"},
			{"-y, --yes", "do not ask; a new machine takes the proposed settings"},
			{"--from NAME", "a new machine takes the settings of template NAME"},
			{"--no", "answer no to each question: keep the machine as it is"},
			{"--recreate", "rebuild the machine on the newest base; keep the home"},
			{"--desktop", "show its desktop too (feature desktop or desktop-gpu)"},
			{"--no-viewer", "with --desktop: only forward it, until Ctrl+C"},
			{"--verbose", "show the full build output"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp start -m ~/src/app -- go test ./...",
			"vmchamp start -d network=filtered features=docker",
			"vmchamp start --desktop",
		},
	},
	"scratch": {
		usage: []string{"scratch [options] [KEY=VALUE...] [-- COMMAND [ARG...]]"},
		about: `Start a scratch machine (no /work; until vmchamp rm) and ssh into its home,
or run COMMAND there. A new one takes the KEY=VALUE of setup as settings.`,
		opts: [][2]string{
			{"-d, --detach", "start it, no ssh session (needed without a terminal)"},
			{"-t, --tty", "with -- COMMAND: give it a terminal (an editor, top)"},
			{"-y, --yes", "do not ask; a new machine takes the proposed settings"},
			{"--from NAME", "a new machine takes the settings of template NAME"},
			{"--no", "answer no to each question: keep the machine as it is"},
			{"--recreate", "rebuild the machine on the newest base; keep the home"},
			{"--desktop", "show its desktop too (feature desktop or desktop-gpu)"},
			{"--no-viewer", "with --desktop: only forward it, until Ctrl+C"},
			{"--verbose", "show the full build output"},
			{"-m, --machine NAME", "the scratch machine NAME, else a new one"},
		},
		examples: []string{
			"vmchamp scratch",
			"vmchamp scratch -m try -- uname -a",
			"vmchamp scratch -m try -d network=internet distro=fedora",
		},
	},
	"stop": {
		usage: []string{"stop [-m NAME|DIR]"},
		about: `Stop the project machine. Its programs end; its disk stays.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp stop",
			"vmchamp stop -m myapp",
		},
	},
	"pull": {
		usage: []string{"pull [-m NAME|DIR]"},
		about: `Fetch the branches of a cloned machine into the project repo as
NAME-ID/BRANCH, uncommitted work as NAME-ID/wip. Nothing is merged.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp pull",
			"vmchamp pull -m myapp",
		},
	},
	"rm": {
		usage: []string{"rm [options]"},
		about: `Remove the machine, settings, network rules, home, logs and ssh entry.
Forget ssh keys only it had. Ask first. The shared image stays.`,
		opts: [][2]string{
			{"--all", "remove every project that has no machine left"},
			{"--leftovers", "remove only what is left of projects that are gone"},
			{"--force", "do not pull the work of a cloned project first"},
			{"-y, --yes", "do not ask"},
			{"-m, --machine NAME|DIR", "a machine, not the one of this directory; repeatable"},
		},
		examples: []string{
			"vmchamp rm",
			"vmchamp rm -m myapp -m ~/src/old",
			"vmchamp rm --leftovers",
		},
	},
	"move": {
		usage: []string{"move [options] NEWDIR", "move --relink [-m NAME]"},
		about: `EXPERIMENTAL: move a project directory with its settings, rules, home
and logs. Stop the machine first; the next start rebuilds it.`,
		examples: []string{
			"vmchamp move -m ~/old/app ~/src/app",
			"vmchamp move -m myapp ~/src/myapp",
			"vmchamp move --relink -m myapp",
		},
	},
	"ls": {
		usage: []string{"ls [--scratch]"},
		about: `List all machines: name (ssh NAME.vmchamp), state, disk and project directory.`,
		opts: [][2]string{
			{"--scratch", "list only the scratch machines"},
		},
		examples: []string{
			"vmchamp ls",
			"vmchamp ls --scratch",
		},
	},
	"status": {
		usage: []string{"status [options]"},
		about: `Show the state, settings and problems of the machine, with fixes. Read-only.
Exit 1 if a check fails.`,
		opts: [][2]string{
			{"--verbose", "also show empty settings and where the files are"},
			{"--ssh-config", "print the ssh config entry of the running machine"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp status",
			"vmchamp status -m myapp",
			"vmchamp status --ssh-config",
		},
	},
	"self": {
		usage: []string{"self COMMAND [options]"},
		about: `Manage vmchamp itself on this host. Works outside a project.`,
		// cmds and descs: selfCmds (self.go)
		examples: []string{
			"vmchamp self status",
			"vmchamp self upgrade",
			"vmchamp self config user=champ",
		},
	},
	"self upgrade": {
		usage: []string{"self upgrade [--check]"},
		about: `Replace this vmchamp with the newest release. Only a newer release
signed with the built-in vmchamp key is installed.`,
		examples: []string{
			"vmchamp self upgrade --check",
			"vmchamp self upgrade",
		},
	},
	"self status": {
		usage: []string{"self status [--verbose]"},
		about: `Check the host for vmchamp: the hypervisor, tools, engines, disk use,
machines and leftovers. Exit 1 if a check fails.`,
		examples: []string{
			"vmchamp self status",
			"vmchamp self status --verbose",
		},
	},
	"self rebuild": {
		usage: []string{"self rebuild [--verbose] [DISTRO ...]"},
		about: `Rebuild the base images in use with today's packages, or only those
of DISTRO. Machines stay; their next start asks to update.`,
		examples: []string{
			"vmchamp self rebuild",
			"vmchamp self rebuild debian fedora",
		},
	},
	"self repair": {
		usage: []string{"self repair [--yes]"},
		about: `Set up the parts of vmchamp again: vm tools, ssh Include. After asking, remove
the builder vm, the login machine and leftovers (old bases, builds, ssh, USB).`,
		examples: []string{
			"vmchamp self repair",
		},
	},
	"self uninstall": {
		usage: []string{"self uninstall [options]"},
		about: `Remove everything vmchamp keeps on this host: machines, images, caches,
settings, homes and ssh files. Show what goes and ask first.`,
		examples: []string{
			"vmchamp self uninstall",
			"vmchamp self uninstall --keep-homes",
		},
	},
	"logs": {
		usage: []string{"logs [options]"},
		about: `Show the end of each project log on the host; inside the machine, journalctl.`,
		opts: [][2]string{
			{"--build", "the last image build"},
			{"--custom", "run_layer and run_user of the custom setup"},
			{"--bridge", "host requests and network refusals"},
			{"--console", "the machine console (vm) or output (container)"},
			{"--previous", "with --console: the vm boot before the last start"},
			{"--builder", "the builder vm's console and network helper"},
			{"--bootstrap", "the last builder bootstrap and its network helper"},
			{"-f, --follow", "keep printing new lines"},
			{"--path", "print the log paths only"},
			{"--raw", "print the log unchanged, with escape codes"},
			{"-m, --machine NAME|DIR", "a machine, not the one of this directory; repeatable"},
			{"--all", "every machine; with -f also those started later"},
			{"--auth", "the login machine of vmchamp auth, not a project"},
		},
		examples: []string{
			"vmchamp logs -f -m web -m api",
			"vmchamp logs --console --raw | less -R",
		},
	},
	"setup": {
		usage: []string{"setup [options] [KEY=VALUE...]"},
		about: `Ask the project settings again, the saved ones as defaults. KEY=VALUE
sets keys without asking; network, auth and a few more apply at once.`,
		// extra: the keys (setupkv.go)
		opts: [][2]string{
			{"--save NAME", "save the settings and network rules as template NAME"},
			{"--from NAME", "take those of template NAME; an unknown one lists all"},
			{"-y, --yes", "do not ask: save without the form"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp setup --from web",
			"vmchamp setup -m myapp network=filtered features=docker,mise",
			"vmchamp setup network=internet-until-stop",
		},
	},
	"features": {
		usage: []string{
			"features [--names]",
			"features COMMAND [options] ...",
		},
		about: `List the features, built-in and yours, those of the project marked.`,
		cmds:  featuresCommands,
		descs: subDescs(featuresCommands, featuresSubDescs),
		opts: [][2]string{
			{"--names", "print only the names, one per line"},
		},
		examples: []string{
			"vmchamp features add docker",
			"vmchamp features new mytools",
		},
	},
	"features add": {
		usage: []string{"features add [-m NAME|DIR] FEATURE..."},
		about: `Add features to the project. The next start applies them: a new
machine, the files in /work and the home stay.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp features add docker",
			"vmchamp features add -m myapp podman mise",
		},
	},
	"features rm": {
		usage: []string{"features rm [-m NAME|DIR] FEATURE..."},
		about: `Remove features from the project. The next start applies it: a new
machine, the files in /work and the home stay.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp features rm docker",
			"vmchamp features rm -m myapp podman mise",
		},
	},
	"features new": {
		usage: []string{"features new NAME [--from FEATURE]"},
		about: `Make your own feature in ~/.config/vmchamp/features/NAME.toml from
a template and check it. No editor opens: vmchamp features edit NAME.`,
		opts: [][2]string{
			{"--from FEATURE", "start from a copy of FEATURE, not the template"},
		},
		examples: []string{
			"vmchamp features new mytools",
			"vmchamp features new mydocker --from docker",
		},
	},
	"features edit": {
		usage: []string{"features edit NAME"},
		about: `Open your feature in $VISUAL or $EDITOR, else vi, and check it
when the editor closes. Built-in features cannot be edited.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp features edit mytools",
		},
	},
	"features delete": {
		usage: []string{"features delete NAME"},
		about: `Delete your own feature, after asking. Projects that still have it
fail to start until vmchamp features rm takes it out.`,
		opts: [][2]string{
			{"-y, --yes", "do not ask"},
		},
		examples: []string{
			"vmchamp features delete mytools",
		},
	},
	"features test": {
		usage: []string{"features test [options] NAME"},
		about: `Install a feature in throwaway layers on each Linux, as a start
would, and show a table of the results.`,
		opts: [][2]string{
			{"--container", "test in containers (default)"},
			{"--vm", "test in VMs"},
			{"--all", "test in containers and VMs"},
			{"--distro LIST", "test on these Linuxes, comma-separated, or all"},
		},
		examples: []string{
			"vmchamp features test docker",
			"vmchamp features test mytools --vm",
			"vmchamp features test docker --distro debian,alma9",
		},
	},
	"self config": {
		usage: []string{
			"self config [KEY=VALUE... | KEY | --unset KEY]",
			"self config edit",
		},
		about: `Show or change the vmchamp settings in ~/.config/vmchamp/config.toml.
Without arguments, list every key with its value; KEY alone prints it.`,
		cmds:  []string{"edit"},
		descs: []string{"open the file in the editor"},
		opts: [][2]string{
			{"--unset KEY", "reset KEY to its default"},
		},
		examples: []string{
			"vmchamp self config",
			"vmchamp self config user=champ theme=dark",
			"vmchamp self config --unset user",
		},
	},
	"self config edit": {
		usage: []string{"self config edit"},
		about: `Open the vmchamp config file in $VISUAL or $EDITOR, else vi. When the
editor closes, report errors and what a change means.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp self config edit",
		},
	},
	"auth": {
		usage: []string{"auth [COMMAND]"},
		about: `Log in once, reuse it in your machines. Without a command, show the status.`,
		extra: [2]string{"EXPERIMENTAL:", authTopExtra},
		cmds:  authCommands,
		descs: subDescs(authCommands, authSubDescs),
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "add, rm: the machine, not the one of this directory"},
			{"--confirm", "ssh add: ask before each use of the key"},
			{"--name NAME", "ssh add: name the key; default: its file name"},
		},
		examples: []string{
			"vmchamp auth",
			"vmchamp auth ssh add -m api ~/.ssh/github",
		},
	},
	"auth ssh": {
		usage: []string{"auth ssh [COMMAND]"},
		about: `Give machines chosen ssh keys through the vmchamp ssh agent. Keys added
with --confirm ask you before each use. Without a command, show the status.`,
		cmds:  sshCommands,
		descs: subDescs(sshCommands, sshSubDescs),
		opts:  [][2]string{},
		examples: []string{
			"vmchamp auth ssh add -m api ~/.ssh/github",
			"vmchamp auth ssh",
		},
	},
	"auth ssh status": {
		usage: []string{"auth ssh status"},
		about: `Show the vmchamp ssh agent, its keys and whether they are loaded.
List the machines with auth = ssh and their keys.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth ssh status"},
	},
	"auth ssh add": {
		usage: []string{"auth ssh add [-m NAME|DIR] [--confirm] [--name NAME] FILE"},
		about: `Give the project machine the private key FILE (.pub beside it):
ssh-add loads it into the vmchamp ssh agent; vmchamp keeps no secret.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
			{"--confirm", "ask before each use of the key"},
			{"--name NAME", "name the key; default: its file name"},
		},
		examples: []string{
			"vmchamp auth ssh add ~/.ssh/github",
			"vmchamp auth ssh add -m api --confirm ~/.ssh/id_ed25519",
		},
	},
	"auth ssh rm": {
		usage: []string{"auth ssh rm [-m NAME|DIR] KEY"},
		about: `Take the key KEY from the project machine, at once. vmchamp forgets and
unloads a key that no machine has any more.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{"vmchamp auth ssh rm github"},
	},
	"auth ssh load": {
		usage: []string{"auth ssh load"},
		about: `Load every recorded key into the vmchamp ssh agent, e.g. after a reboot.
ssh-add asks for passphrases. A start loads the keys of its machine itself.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth ssh load"},
	},
	"auth ssh unload": {
		usage: []string{"auth ssh unload"},
		about: `Take every key out of the vmchamp ssh agent now; what machines have
stays recorded. The next start or auth ssh load loads them again.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth ssh unload"},
	},
	"auth claude": {
		usage: []string{"auth claude COMMAND"},
		about: `Log Claude Code in once, in the login machine vmchamp-auth; machines
with auth = claude get its access token, never its refresh token.`,
		extra: [2]string{"EXPERIMENTAL:", authExtra},
		cmds:  claudeCommands,
		descs: subDescs(claudeCommands, claudeSubDescs),
		opts:  [][2]string{},
		examples: []string{
			"vmchamp auth claude login",
			"vmchamp auth add -m api claude",
		},
	},
	"auth add": {
		usage: []string{"auth add [-m NAME|DIR] TOOL..."},
		about: `Give a machine the login of a tool: claude and codex at once if it runs,
ssh from the next vmchamp start.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp auth add claude",
			"vmchamp auth add -m api codex ssh",
		},
	},
	"auth rm": {
		usage: []string{"auth rm [-m NAME|DIR] TOOL..."},
		about: `Take the login of a tool out of a machine: claude and codex within seconds
(a login of its own stays), the ssh keys at once.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp auth rm claude",
			"vmchamp auth rm -m api ssh",
		},
	},
	"auth claude status": {
		usage: []string{"auth claude status"},
		about: `Show the login, its token, sign-in end and the machines with auth = claude.
Sends one tiny request (about 600 tokens) that counts against your plan.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth claude status"},
	},
	"auth claude login": {
		usage: []string{"auth claude login"},
		about: `Log Claude Code in with your browser, in the login machine vmchamp-auth.
vmchamp makes it the first time, stops it after, starts it only to renew.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth claude login"},
	},
	"auth claude refresh": {
		usage: []string{"auth claude refresh"},
		about: `Renew the token: start the login machine, have Claude Code renew it, hand
it to the running machines. Claude Code renews only in the last minutes.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth claude refresh"},
	},
	"auth claude logout": {
		usage: []string{"auth claude logout"},
		about: `Log Claude Code out in the login machine. The bridges of the machines take
the login out of them; the login machine stays, stopped (self repair).`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth claude logout"},
	},
	"auth codex": {
		usage: []string{"auth codex COMMAND"},
		about: `Log Codex in once, in the login machine vmchamp-auth; machines with
auth = codex get its access token, never its refresh token.`,
		extra: [2]string{"EXPERIMENTAL:", codexExtra},
		cmds:  codexCommands,
		descs: subDescs(codexCommands, codexSubDescs),
		opts:  [][2]string{},
		examples: []string{
			"vmchamp auth codex login",
			"vmchamp auth add -m api codex",
		},
	},
	"auth codex status": {
		usage: []string{"auth codex status"},
		about: `Show the login, its token and the machines with auth = codex. Asks Codex
whether the login is active: no model request, nothing of your plan.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth codex status"},
	},
	"auth codex login": {
		usage: []string{"auth codex login"},
		about: `Log Codex in with a device code, in the login machine vmchamp-auth.
vmchamp makes it the first time, stops it after, starts it only to renew.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth codex login"},
	},
	"auth codex refresh": {
		usage: []string{"auth codex refresh"},
		about: `Renew the token now in the login machine and hand it to the running
machines. vmchamp does so about once a day by itself.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth codex refresh"},
	},
	"auth codex logout": {
		usage: []string{"auth codex logout"},
		about: `Log Codex out in the login machine. OpenAI then refuses the tokens of all
machines at once; their bridges take the login out.`,
		opts:     [][2]string{},
		examples: []string{"vmchamp auth codex logout"},
	},
	"skill": {
		usage: []string{"skill [--machine]"},
		about: `Print the Agent Skill (SKILL.md) that teaches an AI agent on this
host to use vmchamp. It matches this vmchamp.`,
		opts: [][2]string{
			{"--machine", "print vmchamp-machine, the skill for agents in a machine"},
		},
		examples: []string{
			"vmchamp skill",
			"mkdir -p ~/.claude/skills/vmchamp",
			"vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md",
		},
	},
	"completion": {
		usage: []string{
			"completion --install [SHELL]",
			"completion --uninstall [SHELL]",
			"completion SHELL",
		},
		about: `Set up shell completion for bash, zsh or fish, or print its script.`,
		examples: []string{
			"vmchamp completion --install",
			"source <(vmchamp completion bash)",
		},
	},
	"unattended": {
		usage: []string{"unattended COMMAND [options]"},
		about: `Print JSON for agents, scripts and CI. These never ask; only desktop
changes something (it starts the machine desktop).`,
		cmds: []string{"status", "ls", "blocked", "groups", "filter", "self status", "desktop"},
		descs: []string{
			"print the project machine",
			"print all machines",
			"print what mode filtered refused",
			"print the groups network rules can use",
			"print the network rules",
			"print vmchamp self status",
			"forward the machine desktop, print its socket",
		},
		examples: []string{
			"vmchamp unattended status",
			"vmchamp unattended blocked --recent",
			"vmchamp unattended self status",
		},
	},
	"unattended status": {
		usage: []string{"unattended status [-m NAME|DIR]"},
		about: `Print the project machine as JSON, as seen from the host.
Read-only; takes no lock.`,
		examples: []string{
			"vmchamp unattended status",
			"vmchamp unattended status -m myapp",
		},
	},
	"unattended ls": {
		usage: []string{"unattended ls [--scratch]"},
		about: `Print all machines as JSON, as vmchamp ls lists them. Read-only.`,
		examples: []string{
			"vmchamp unattended ls",
		},
	},
	"unattended blocked": {
		usage: []string{"unattended blocked [options]"},
		about: `Print what mode filtered refused as JSON, with the rule that would
allow each target. Read-only.`,
		examples: []string{
			"vmchamp unattended blocked",
			"vmchamp unattended blocked --recent --since 1h",
		},
	},
	"unattended groups": {
		usage: []string{"unattended groups [-m NAME|DIR] [@GROUP ...]"},
		about: `Print the groups the project rules can use as JSON, or only @GROUP.
A name group given as @GROUP also lists its DNS addresses. Read-only.`,
		examples: []string{
			"vmchamp unattended groups",
			"vmchamp unattended groups @debian @github",
		},
	},
	"unattended filter": {
		usage: []string{"unattended filter [-m NAME|DIR]"},
		about: `Print the project network rules as JSON: rules, comments, errors
and warnings. Read-only.`,
		examples: []string{
			"vmchamp unattended filter",
		},
	},
	"unattended desktop": {
		usage: []string{"unattended desktop [options]"},
		about: `Start the desktop of the running machine, forward it to a VNC socket on
the host until killed, and print it as one JSON line. Opens no viewer.`,
		opts: [][2]string{
			{"--stop", "stop the machine desktop"},
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp unattended desktop",
			"vmchamp unattended desktop --stop",
		},
	},
	"unattended self status": {
		usage: []string{"unattended self status"},
		about: `Print vmchamp self status as JSON, every check included. Read-only.`,
		examples: []string{
			"vmchamp unattended self status",
		},
	},
	"mounts": {
		usage: []string{
			"mounts [-m NAME|DIR | --global]",
			"mounts COMMAND [options] ...",
		},
		about: `List the host dirs in the machine (under /vmchamp/host) and the
machine dirs open on the host.`,
		cmds:  mountsCommands,
		descs: subDescs(mountsCommands, mountsSubDescs),
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
			{"--global", "the mounts of every machine, not those of the project"},
		},
		examples: []string{
			"vmchamp mounts add ~/dotfiles",
			"vmchamp mounts open /home/champ/build ~/mnt/build",
		},
	},
	"mounts open": {
		usage: []string{"mounts open [-m NAME|DIR] MACHINE_PATH HOST_DIR"},
		about: `Mount MACHINE_PATH of the running machine at HOST_DIR on the host
(sshfs; NFS on a Mac). HOST_DIR must be empty and outside the project.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
		},
		examples: []string{
			"vmchamp mounts open /home/champ/build ~/mnt/build",
			"vmchamp mounts open -m api /var/log ~/mnt/api-logs",
		},
	},
	"mounts close": {
		usage: []string{"mounts close HOST_DIR"},
		about: `Unmount a dir that mounts open mounted, lazily if it is busy (not
on a Mac). Remove the dir if mounts open made it.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp mounts close ~/mnt/build",
		},
	},
	"mounts add": {
		usage: []string{"mounts add [options] DIR..."},
		about: `Mount host dirs in the machine, read-only unless --rw. The next start
applies it; /work and the home stay.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
			{"--global", "every machine (the vmchamp config)"},
			{"--rw", "the machine may write in it (asks first)"},
			{"-y, --yes", "do not ask (--rw, a sensitive dir)"},
		},
		examples: []string{
			"vmchamp mounts add ~/dotfiles ~/notes",
			"vmchamp mounts add --rw ~/ai/scratch",
		},
	},
	"mounts rm": {
		usage: []string{"mounts rm [-m NAME|DIR | --global] DIR..."},
		about: `Take dirs off the mounts. The next start applies it.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not the one of this directory"},
			{"--global", "those of every machine (the vmchamp config)"},
		},
		examples: []string{
			"vmchamp mounts rm ~/notes ~/dotfiles",
		},
	},
	"help": {
		usage: []string{"help [--guide]"},
		about: `Show the vmchamp overview, or the whole guide.`,
		examples: []string{
			"vmchamp help",
			"vmchamp help --guide",
		},
	},
	"fork": {
		usage: []string{
			"fork [options] DIR | [USER@]HOST:DIR",
			"fork [-m NAME|DIR] [--no-dir] --save FILE",
			"fork [--yes] [--name NEW] --from FILE [DIR]",
		},
		about: `EXPERIMENTAL: copy a project with its home, settings and rules to DIR on this
host or, over ssh, on another; or to a file (--save) and out of it (--from).`,
		examples: []string{
			"vmchamp fork -m myapp --name fedora ~/src/myapp-fedora",
			"vmchamp fork -m myapp me@desktop:~/src/myapp",
			"vmchamp fork --from /mnt/usb/myapp.vmchamp ~/src/myapp",
		},
	},
}

// pageNames are all page names: each command in overview order, then the
// hidden ones, each followed by its subcommands.
func pageNames() []string {
	var names []string
	var add func(name string)
	add = func(name string) {
		names = append(names, name)
		for _, c := range pages[name].cmds {
			add(name + " " + c)
		}
	}
	for _, d := range allDocs() {
		add(d.name)
	}
	return names
}

// parentPage is the page that lists name as a subcommand; "" for a
// command.
func parentPage(name string) string {
	for p := name; strings.Contains(p, " "); {
		p = p[:strings.LastIndex(p, " ")]
		if _, ok := pages[p]; ok {
			return p
		}
	}
	return ""
}

// helpName is the deepest page that name plus the words of args names;
// options and anything after -- are ignored.
func helpName(name string, args []string) string {
	words := name
	for _, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		next := words + " " + a
		if !slices.ContainsFunc(pageNames(), func(n string) bool { return n == next || strings.HasPrefix(n, next+" ") }) {
			break
		}
		words = next
	}
	for {
		if _, ok := pages[words]; ok || !strings.Contains(words, " ") {
			return words
		}
		words = words[:strings.LastIndex(words, " ")]
	}
}

// helpFirst moves a leading --help after the subcommand words (self --help
// status), so the subcommand prints its own page.
func helpFirst(name string, args []string) []string {
	if len(args) == 0 || !isHelp(args[0]) {
		return args
	}
	sub := helpName(name, args)
	if sub == name {
		return args
	}
	return append(strings.Fields(strings.TrimPrefix(sub, name+" ")), "--help")
}

// filterHelp prints the requested filter (sub)command page and exits if
// args ask for help.
func filterHelp(args []string) {
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	if slices.ContainsFunc(args[:end], isHelp) {
		commandHelp(os.Stdout, helpName("filter", args), nil)
		os.Exit(0)
	}
}

// authTopExtra is what vmchamp auth --help says of its experimental
// commands; each has its own note.
const authTopExtra = `  Some commands are marked as experimental. Please read their --help
  carefully before you use them.`

// authExtra is authNote as auth claude's page shows it.
const authExtra = `  May break with a Claude Code update. I'm no lawyer: vmchamp hands your own
  login to your own machines, and only the unmodified Claude Code uses it.
  Anthropic has not explicitly said whether this is allowed or not. Use at
  your own risk.`

// codexExtra is codexNote as auth codex's page shows it, and codexEndsAll.
const codexExtra = `  May break with a Codex update. I'm no lawyer: vmchamp hands your own login
  to your own machines, and only the unmodified Codex uses it. OpenAI has not
  explicitly said whether this is allowed or not. Use at your own risk.
  A logout or revoke anywhere ends the login in all machines.`

// experimental prefixes the description of an unfinished command.
const experimental = "EXPERIMENTAL:"

func writePage(w io.Writer, p page) {
	for i, u := range p.usage {
		head := "Usage:"
		if i > 0 {
			head = "      "
		}
		fmt.Fprintf(w, "%s vmchamp %s\n", ui.Bold(head), u)
	}
	about := strings.TrimSpace(p.about)
	if rest, ok := strings.CutPrefix(about, experimental); ok {
		about = ui.Bold(ui.Red(experimental)) + rest
	}
	fmt.Fprintf(w, "\n%s\n", about)
	if p.extra[0] != "" {
		fmt.Fprintf(w, "\n%s\n%s\n", ui.Bold(p.extra[0]), p.extra[1])
	}
	if len(p.cmds) > 0 {
		var rows [][2]string
		for i, c := range p.cmds {
			rows = append(rows, [2]string{c, p.descs[i]})
		}
		writeColumn(w, "Commands:", rows)
	}
	writeOptions(w, p.opts)
	fmt.Fprintf(w, "\n%s\n", ui.Bold("Examples:"))
	for _, e := range p.examples {
		fmt.Fprintf(w, "  %s\n", e)
	}
}

func writeOptions(w io.Writer, opts [][2]string) {
	writeColumn(w, "Options:", append(slices.Clone(opts), [2]string{"-h, --help", "show this help"}))
}

// writeColumn writes two-column rows under title; the second column may
// span lines.
func writeColumn(w io.Writer, title string, rows [][2]string) {
	width := 0
	for _, r := range rows {
		width = max(width, len(r[0]))
	}
	fmt.Fprintf(w, "\n%s\n", ui.Bold(title))
	for _, r := range rows {
		lines := strings.Split(r[1], "\n")
		fmt.Fprintf(w, "  %s  %s\n", ui.Cyan(pad(r[0], width)), lines[0])
		for _, l := range lines[1:] {
			fmt.Fprintf(w, "  %s  %s\n", strings.Repeat(" ", width), l)
		}
	}
}
