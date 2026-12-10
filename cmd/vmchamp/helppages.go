package main

// Help pages of all commands and subcommands (vmchamp X --help). The
// Usage blocks in guide/ are these pages (TestGuideUsage; -update
// rewrites them).
//
// A new subcommand needs: its page in pages, its line in its parent's
// cmds and descs, and its section in guide/<command>.md.

import (
	"context"
	"fmt"
	"io"
	"maps"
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

var filterSubOrder = []string{"add", "rm", "blocked", "test", "groups"}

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
// UPPERCASE placeholders, 1–3 examples; at most 20 lines of at most 80
// columns (TestHelpPages).
var pages = map[string]page{
	"filter": {
		usage: []string{
			"filter [--verbose] [-m NAME|DIR]",
			"filter COMMAND [options] ...",
		},
		about: `Open the filter view, an easy screen for the rules of mode filtered
and what they blocked. Without a terminal, print the rules.`,
		cmds:  filterSubOrder,
		descs: subDescs(filterSubOrder, filterSubDescs),
		opts: [][2]string{
			{"--verbose", "list rules with each shared host, also in a terminal"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp filter add allow name/https github.com:@https",
		},
	},
	"filter add": {
		usage: []string{"filter add [options] [RULE]"},
		about: `Add a network rule, last by default. No RULE: pick from what was blocked.`,
		extra: [2]string{"RULE:", `  allow|deny ip/tcp|ip/udp|ip/icmp NET|@GROUP|NAME:PORTS
  allow|deny name/https|name/http NAME|*.NAME|*|@GROUP:PORTS`},
		opts: [][2]string{
			{"--top", "insert as the first rule"},
			{"--at N", "insert as rule N"},
			{"--note TEXT", "add TEXT as a comment"},
			{"--for DURATION", "remove the rule after DURATION (1m to 24h)"},
			{"--verbose", "list the shared hosts the rule opens"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp filter add allow name/https registry.npmjs.org:@https",
			"vmchamp filter add --for 10m allow ip/tcp 1.2.3.4/32:22",
		},
	},
	"filter rm": {
		usage: []string{"filter rm [-m NAME|DIR] N | tN | RULE"},
		about: `Remove rule N, the timed rule tN, or every rule with the text RULE.
Without an argument, in a terminal, pick one in the filter view.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp filter rm 2",
			"vmchamp filter rm t1",
			"vmchamp filter rm allow name/https github.com:@https",
		},
	},
	"filter blocked": {
		usage: []string{"filter blocked [options] [TEXT]"},
		about: `Show what the rules refused, with the rule that would allow it.
TEXT shows only the targets that contain it.`,
		opts: [][2]string{
			{"--recent", "sort by last seen, not by count"},
			{"--since DURATION", "show only targets seen in the last DURATION"},
			{"--kind KIND", "show only refusals of KIND: dns, tcp, udp or icmp"},
			{"--follow", "show new blocks as they happen"},
			{"--clear", "empty the record; asks first"},
			{"-y, --yes", "do not ask"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp filter blocked",
			"vmchamp filter blocked --recent --since 1h",
			"vmchamp filter blocked --kind dns pypi",
		},
	},
	"filter test": {
		usage: []string{"filter test [--udp] [-m NAME|DIR] TARGET"},
		about: `Show which rule decides a connection to TARGET: a URL, NAME:PORT or
ADDRESS:PORT. Exit 0 if allowed, 1 if denied, 2 on errors.`,
		opts: [][2]string{
			{"--udp", "test a udp connection, not tcp"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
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
			"filter groups show [--verbose] [-m NAME|DIR] @GROUP",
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
		usage: []string{"filter groups show [--verbose] [-m NAME|DIR] @GROUP"},
		about: `Show a group: its entries, content, origin and the rules that use it.
A name group also shows the addresses the machine's DNS gave lately.`,
		opts: [][2]string{
			{"--verbose", "list every network, address and name, with times"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp filter groups show @debian",
			"vmchamp filter groups show --verbose @private",
		},
	},
	"start": {
		usage: []string{"start [options]"},
		about: `Start the project's machine and connect with ssh, in /work. The
first start asks the settings and builds the machine.`,
		opts: [][2]string{
			{"-d, --detach", "start it, no ssh session (needed without a terminal)"},
			{"-y, --yes", "do not ask"},
			{"--no", "answer no to each question: keep the machine as it is"},
			{"--recreate", "rebuild the machine on the newest base; keep the home"},
			{"--verbose", "show the full build output"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp start",
			"vmchamp start -m ~/src/app",
			"vmchamp start -d -y",
		},
	},
	"scratch": {
		usage: []string{"scratch [options]"},
		about: `Start a scratch machine and connect with ssh, in its home. It has
no project and no /work, and stays until vmchamp rm.`,
		opts: [][2]string{
			{"-d, --detach", "start it, no ssh session (needed without a terminal)"},
			{"-y, --yes", "do not ask"},
			{"--no", "answer no to each question: keep the machine as it is"},
			{"--recreate", "rebuild the machine on the newest base; keep the home"},
			{"--verbose", "show the full build output"},
			{"-m, --machine NAME", "the scratch machine NAME, else a new one"},
		},
		examples: []string{
			"vmchamp scratch",
			"vmchamp scratch -m try",
		},
	},
	"stop": {
		usage: []string{"stop [-m NAME|DIR]"},
		about: `Stop the project's machine. Its programs end; its disk stays.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp stop",
			"vmchamp stop -m myapp",
		},
	},
	"pull": {
		usage: []string{"pull [-m NAME|DIR]"},
		about: `Fetch a cloned machine's branches into the project's repo as
NAME-ID/BRANCH, uncommitted work as NAME-ID/wip. Merge nothing.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp pull",
			"vmchamp pull -m myapp",
		},
	},
	"rm": {
		usage: []string{"rm [options]"},
		about: `Remove the machine, settings, network rules, home, logs and ssh entry.
Ask first. The shared image stays.`,
		opts: [][2]string{
			{"--all", "remove every project that has no machine left"},
			{"--leftovers", "remove only what is left of projects that are gone"},
			{"--force", "do not pull a cloned project's work first"},
			{"-y, --yes", "do not ask"},
			{"-m, --machine NAME|DIR", "a machine, not this directory's; repeatable"},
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
and logs. Stop the machine first; the next start rebuilds it. --relink:
after a plain mv, take over a project whose directory is gone, here.`,
		examples: []string{
			"vmchamp move -m ~/old/app ~/src/app",
			"vmchamp move -m myapp ~/src/myapp",
			"vmchamp move --relink -m myapp",
		},
	},
	"ls": {
		usage: []string{"ls [--scratch]"},
		about: `List all machines: name (ssh host NAME.vmchamp), state and project directory.`,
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
		about: `Show the machine's state, settings and problems with fixes. Read-only.
Exit 1 if a check fails.`,
		opts: [][2]string{
			{"--verbose", "also show empty settings and where the files are"},
			{"--ssh-config", "print the running machine's ssh config entry"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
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
signed with vmchamp's built-in key is installed.`,
		examples: []string{
			"vmchamp self upgrade --check",
			"vmchamp self upgrade",
		},
	},
	"self status": {
		usage: []string{"self status [--verbose]"},
		about: `Check the host for vmchamp: KVM, tools, engines, disk use, machines
and leftovers. Exit 1 if a check fails.`,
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
		about: `Set up vmchamp's own parts again: vm tools, ssh Include, builder vm.
Ask, then remove what killed builds left. Machines stay untouched.`,
		examples: []string{
			"vmchamp self repair",
		},
	},
	"self uninstall": {
		usage: []string{"self uninstall [--stop] [--keep-homes] [--yes]"},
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
			{"--custom", "the custom setup's run_layer and run_user"},
			{"--bridge", "host requests and network refusals"},
			{"--console", "the machine's console (vm) or output (container)"},
			{"--builder", "the vm builder's console and network helper"},
			{"--bootstrap", "the last builder bootstrap and its network helper"},
			{"-f, --follow", "keep printing new lines"},
			{"--path", "print the log paths only"},
			{"--raw", "print the log unchanged, with escape codes"},
			{"-m, --machine NAME|DIR", "a machine, not this directory's; repeatable"},
			{"--all", "every machine; with -f also those started later"},
		},
		examples: []string{
			"vmchamp logs -f -m web -m api",
			"vmchamp logs --console --raw | less -R",
		},
	},
	"setup": {
		usage: []string{"setup [-m NAME|DIR] [KEY=VALUE...]"},
		about: `Ask the project settings again, with the saved ones as defaults. With
KEY=VALUE, set those keys without asking; network= switches a running
machine at once. The next start applies the rest.`,
		// extra: the keys (setupkv.go)
		examples: []string{
			"vmchamp setup",
			"vmchamp setup cpus=4 memory=8G",
			"vmchamp setup -m myapp network=filtered features=docker,mise",
		},
	},
	"features": {
		usage: []string{
			"features [--names]",
			"features COMMAND [options] ...",
		},
		about: `List the features, built-in and yours, the project's marked.`,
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
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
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
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp features rm docker",
			"vmchamp features rm -m myapp podman mise",
		},
	},
	"features new": {
		usage: []string{"features new NAME [--from FEATURE]"},
		about: `Make your own feature in ~/.config/vmchamp/features/NAME.toml and
open it in the editor; vmchamp checks it when the editor closes.`,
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
		opts: [][2]string{},
		examples: []string{
			"vmchamp features delete mytools",
		},
	},
	"features test": {
		usage: []string{"features test NAME [options]"},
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
		about: `Show or change vmchamp's settings in ~/.config/vmchamp/config.toml.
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
		about: `Open vmchamp's config file in $VISUAL or $EDITOR, else vi. When the
editor closes, report errors and what a change means.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp self config edit",
		},
	},
	"network": {
		usage: []string{
			"network [-m NAME|DIR]",
			"network [--for DURATION] [-m NAME|DIR] MODE",
		},
		about: `Show or change the machine's network mode: all, internet, filtered
or closed. It never asks, so scripts can use it.`,
		opts: [][2]string{
			{"--for DURATION", "switch for DURATION only (1m to 24h), then back"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp network",
			"vmchamp network filtered",
			"vmchamp network --for 10m internet",
		},
	},
	"skill": {
		usage: []string{"skill [--machine]"},
		about: `Print the Agent Skill (SKILL.md) that teaches an AI agent on this
host to use vmchamp. It matches this vmchamp.`,
		opts: [][2]string{
			{"--machine", "print vmchamp-machine, the skill for agents in a machine"},
		},
		examples: []string{
			"vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md",
			"vmchamp skill --machine",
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
		about: `Print JSON for agents, scripts and CI. These never ask and change nothing.`,
		cmds:  []string{"status", "ls", "blocked", "groups", "filter", "self status"},
		descs: []string{
			"print the project's machine",
			"print all machines",
			"print what mode filtered refused",
			"print the groups network rules can use",
			"print the network rules",
			"print vmchamp self status",
		},
		examples: []string{
			"vmchamp unattended status",
			"vmchamp unattended blocked --recent",
			"vmchamp unattended self status",
		},
	},
	"unattended status": {
		usage: []string{"unattended status [-m NAME|DIR]"},
		about: `Print the project's machine as JSON, as seen from the host.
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
		about: `Print the groups the project's rules can use as JSON, or only @GROUP.
A name group given as @GROUP also lists its DNS addresses. Read-only.`,
		examples: []string{
			"vmchamp unattended groups",
			"vmchamp unattended groups @debian @github",
		},
	},
	"unattended filter": {
		usage: []string{"unattended filter [-m NAME|DIR]"},
		about: `Print the project's network rules as JSON: rules, comments, timed
rules, errors and warnings. Read-only.`,
		examples: []string{
			"vmchamp unattended filter",
		},
	},
	"unattended self status": {
		usage: []string{"unattended self status"},
		about: `Print vmchamp self status as JSON, every check included. Read-only.`,
		examples: []string{
			"vmchamp unattended self status",
		},
	},
	"secret": {
		usage: []string{
			"secret [-m NAME|DIR]",
			"secret COMMAND [options] ...",
		},
		about: `List the secrets the project's machine may ask for with
vmchamp-secret, each by a name, with what it may read now.`,
		cmds:  secretCommands,
		descs: subDescs(secretCommands, secretSubDescs),
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token'",
			"vmchamp secret pending",
		},
	},
	"mounts": {
		usage: []string{
			"mounts [-m NAME|DIR | --global]",
			"mounts COMMAND [options] ...",
		},
		about: `List the mounts both ways. Into the machine: the host dirs it sees
beside /work and its home, live, read-only unless rw, each under
/vmchamp/host at its host path. From the machine: its dirs open on the
host with sshfs. --global: every machine's host dirs.`,
		cmds:  mountsCommands,
		descs: subDescs(mountsCommands, mountsSubDescs),
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
			{"--global", "every machine's mounts, not the project's"},
		},
		examples: []string{
			"vmchamp mounts add ~/dotfiles",
			"vmchamp mounts open ~/src ~/mnt/src",
		},
	},
	"mounts open": {
		usage: []string{"mounts open [-m NAME|DIR] MACHINE_PATH HOST_DIR"},
		about: `Mount a dir of the running machine on the host with the host's sshfs,
over vmchamp's ssh entry. MACHINE_PATH: absolute, or in the machine
user's home (~/src, src). HOST_DIR: empty or made, outside the project.
The machine serves the files: its absolute symlinks stay in the mount,
setuid and devices do nothing. stop and rm close it.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp mounts open ~/src ~/mnt/src",
			"vmchamp mounts open -m api /var/log ~/mnt/api-logs",
		},
	},
	"mounts close": {
		usage: []string{"mounts close HOST_DIR"},
		about: `Unmount a dir mounts open mounted, of any machine; a busy one lazily
(it goes once nothing uses it). A dir open made goes too.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp mounts close ~/mnt/src",
		},
	},
	"mounts add": {
		usage: []string{"mounts add [-m NAME|DIR | --global] [--rw [--yes]] DIR..."},
		about: `Mount host dirs in the project's machine (--global: in every machine),
read-only: root in the machine cannot write either. --rw lets it write,
after a warning; so does a dir with keys or tokens (~/.ssh). The next
start applies it: a vm takes it, a container is replaced (/work and the
home stay).`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
			{"--global", "every machine (vmchamp's config)"},
			{"--rw", "the machine may write in it (asks first)"},
			{"-y, --yes", "do not ask (--rw, keys or tokens)"},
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
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
			{"--global", "every machine's (vmchamp's config)"},
		},
		examples: []string{
			"vmchamp mounts rm ~/notes ~/dotfiles",
		},
	},
	"secret add": {
		usage: []string{
			"secret add [options] NAME SOURCE",
			"secret add [options] NAME --cmd -- PROGRAM [ARG...]",
		},
		about: `List SOURCE as NAME: a host file, keyring:ATTR=VALUE,... (the desktop's
keyring) or rbw:ENTRY[#FIELD]; with --cmd, a command that prints it. The
machine asks with vmchamp-secret NAME and gets it only once you say yes.`,
		opts: [][2]string{
			{"--cmd", "the words after -- are a command that prints it"},
			{"--comment TEXT", "say what it is; the machine sees it with the name"},
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp secret add gh-token ~/.config/gh/token --comment 'GitHub token'",
			"vmchamp secret add npm 'keyring:Title=npm token'",
			"vmchamp secret add db --cmd -- ~/bin/get-db-pass",
		},
	},
	"secret rm": {
		usage: []string{"secret rm [-m NAME|DIR] NAME"},
		about: `Take NAME off the list; what you allowed for it ends at once.`,
		opts: [][2]string{
			{"-m, --machine NAME|DIR", "the machine, not this directory's"},
		},
		examples: []string{
			"vmchamp secret rm gh-token",
		},
	},
	"secret pending": {
		usage: []string{"secret pending"},
		about: `Answer the machines' open requests, newest first: o once, t 10 min,
s until the machine stops, n deny. Without a terminal it only lists them.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp secret pending",
		},
	},
	"fork": {
		usage: []string{"fork [options] [USER@]HOST:DIR"},
		about: `EXPERIMENTAL: copy the project to another host over ssh: directory,
home, settings, rules and the groups and features they use. Ask first; this
copy stays.`,
		examples: []string{
			"vmchamp fork -m myapp me@desktop:~/src/myapp",
			"vmchamp fork --no-dir -m ~/src/app desktop:src/app",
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

// helpComplete completes vmchamp help: commands and aliases, then
// subcommands.
func helpComplete(_ context.Context, w io.Writer, words []string) {
	cur, typed := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	if len(typed) == 0 {
		for _, d := range docs {
			cs = append(cs, cand{d.name, d.summary})
		}
		for _, a := range slices.Sorted(maps.Keys(aliases)) {
			cs = append(cs, cand{a, "same as " + aliases[a]})
		}
		writeCands(w, cs, cur)
		return
	}
	if a, ok := aliases[typed[0]]; ok {
		typed = append([]string{a}, typed[1:]...)
	}
	if !slices.ContainsFunc(docs, func(d doc) bool { return d.name == typed[0] }) {
		return // not a command, or a hidden one
	}
	name := strings.Join(typed, " ")
	p := pages[name]
	for i, c := range p.cmds {
		if !strings.Contains(c, " ") {
			cs = append(cs, cand{c, p.descs[i]})
		}
	}
	writeCands(w, cs, cur)
}
