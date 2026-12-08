package main

// The help has two pages of each command, as git's: vmchamp X --help
// prints the short page (usage, a sentence or two, the subcommands,
// the options, examples, where there is more) and vmchamp help X the
// full page: the short page's content, then the details, through a
// pager on a terminal. A subcommand has its own short page; its full
// page is a section of its command's, vmchamp help X Y opens that at
// the section. The short pages are in pages; the details of each
// command are in helptext/<X>.txt, embedded, a subcommand's as the
// section "# Y" there. The full pages are generated into
// docs/help/<X>.md (go generate; TestHelpDocs fails on a stale one).
//
// A new subcommand needs: its page in pages, its line in its parent's
// cmds and descs, its section in helptext/<command>.txt, and go
// generate ./cmd/vmchamp for the doc.

//go:generate env VMCHAMP_HELP_UPDATE=1 go test -count=1 -run ^TestHelp .

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// page is the short page of a command or subcommand.
type page struct {
	usage []string // the usage lines, after "vmchamp "
	about string   // one or two short sentences
	cmds  []string // the subcommands, in order: the words after the page's name
	descs []string // each subcommand's line, as cmds
	// opts: option, what it does; -h, --help comes last. nil: those
	// of the command's flag set (commandHelp).
	opts     [][2]string
	examples []string // whole command lines
}

// filterSubOrder is the order filter's page lists its subcommands in.
var filterSubOrder = []string{"add", "rm", "blocked", "test", "groups"}

// groupsSubOrder is the order filter groups' page lists its
// subcommands in.
var groupsSubOrder = []string{"show"}

// subDescs are the lines of names in descs, in order.
func subDescs(names []string, descs map[string]string) []string {
	var out []string
	for _, n := range names {
		out = append(out, descs[n])
	}
	return out
}

// pages are the short pages, by the command's words.
var pages = map[string]page{
	"filter": {
		usage: []string{
			"filter [name | dir] [--verbose]",
			"filter <command> [name | dir] ...",
		},
		about: `The project's network rules for network mode filtered. In a terminal
it opens the filter view (? there shows its keys), else it lists them.`,
		cmds:  filterSubOrder,
		descs: subDescs(filterSubOrder, filterSubDescs),
		opts: [][2]string{
			{"--verbose", "list the rules, also in a terminal, with each shared host"},
		},
		examples: []string{
			"vmchamp filter",
			"vmchamp filter add allow name/https github.com:@https",
			"vmchamp filter test https://pypi.org/simple",
			"vmchamp filter blocked --recent",
		},
	},
	"filter add": {
		usage: []string{"filter add [name | dir] [options] RULE"},
		about: `Adds RULE to the project's network rules, last by default. Without
RULE, in a terminal, it opens the filter view on what was blocked.`,
		opts: [][2]string{
			{"--top", "make it the first rule"},
			{"--at N", "make it rule N, counted from 1"},
			{"--note TEXT", "write TEXT after it as its comment"},
			{"--for DURATION", "allow it only for a while: 1m to 24h, as 10m"},
			{"--verbose", "name each shared host the rule opens"},
		},
		examples: []string{
			"vmchamp filter add allow name/https registry.npmjs.org:@https",
			"vmchamp filter add --top deny ip/tcp @lan:@allports",
			"vmchamp filter add --note 'docs' allow name/https '*.example.com:@https'",
			"vmchamp filter add --for 10m allow ip/tcp 1.2.3.4/32:22",
		},
	},
	"filter rm": {
		usage: []string{"filter rm [name | dir] N | tN | RULE"},
		about: `Removes rule N as vmchamp filter numbers it, or every rule with the
text RULE. tN ends the timed rule tN now. Without an argument, in a
terminal, it opens the filter view on the rules.`,
		examples: []string{
			"vmchamp filter rm 3",
			"vmchamp filter rm t1",
			"vmchamp filter rm allow name/https github.com:@https",
		},
	},
	"filter blocked": {
		usage: []string{"filter blocked [name | dir] [options] [TEXT]"},
		about: `What the rules refused, by target, with the rule line that would
allow it. TEXT shows only the targets it fits.`,
		opts: [][2]string{
			{"--recent", "sort by last seen, not by count"},
			{"--since TIME", "only those seen within TIME, as 1h or 30m"},
			{"--kind KIND", "only those refused as KIND: dns, tcp, udp or icmp"},
			{"--follow", "show each new block as it happens, until Ctrl+C"},
			{"--clear", "empty the record; asks first in a terminal"},
		},
		examples: []string{
			"vmchamp filter blocked",
			"vmchamp filter blocked --recent --since 1h",
			"vmchamp filter blocked --kind dns pypi",
			"vmchamp filter blocked --follow",
		},
	},
	"filter test": {
		usage: []string{"filter test [name | dir] [--udp] TARGET"},
		about: `Says which rule decides a connection to TARGET, and why. TARGET is
a URL, NAME:PORT, a name, ADDRESS:PORT or host:PORT for the host. No
machine needs to run. It exits 0 if allowed, 1 if denied, 2 on errors.`,
		opts: [][2]string{
			{"--udp", "a udp connection, not tcp"},
		},
		examples: []string{
			"vmchamp filter test https://pypi.org/simple",
			"vmchamp filter test github.com:22",
			"vmchamp filter test 10.0.0.5:5432",
			"vmchamp filter test --udp 8.8.8.8:53",
		},
	},
	"filter groups": {
		usage: []string{
			"filter groups",
			"filter groups show [name | dir] [--verbose] @GROUP",
		},
		about: `The groups the network rules may use, the same for every project (no
project needed). In a terminal it opens the filter view on them (?
there shows its keys), where your own, the global ones, are made and
changed; else it lists them, each with its kind, where it comes from
and its content in short.`,
		cmds:  groupsSubOrder,
		descs: subDescs(groupsSubOrder, groupsSubDescs),
		examples: []string{
			"vmchamp filter groups",
			"vmchamp filter groups show @debian",
		},
	},
	"filter groups show": {
		usage: []string{"filter groups show [name | dir] [--verbose] @GROUP"},
		about: `Shows the group as written, what it holds, where it comes from and
the rules that use it. A name group also shows the addresses the
running machine's DNS gave for its names lately.`,
		opts: [][2]string{
			{"--verbose", "every network, address and name, with its times"},
		},
		examples: []string{
			"vmchamp filter groups show @debian",
			"vmchamp filter groups show @lan",
			"vmchamp filter groups show --verbose @private",
		},
	},
	"start": {
		usage: []string{"start [options] [name | dir]"},
		about: `Starts the project's machine and connects to it with ssh, in /work.
The first start asks the settings and builds what the machine needs.`,
		opts: [][2]string{
			{"--recreate", "the machine anew on the newest base, features too; home kept"},
			{"--verbose", "show the whole output of a build, not the progress line"},
		},
		examples: []string{
			"vmchamp start",
			"vmchamp start myapp",
			"vmchamp start ~/src/app",
			"vmchamp start --recreate",
		},
	},
	"scratch": {
		usage: []string{"scratch [options] [name]"},
		about: `Starts a scratch machine and connects to it with ssh, in its home. A
scratch machine has no project and no /work. It stays until rm.`,
		opts: [][2]string{
			{"--recreate", "the machine anew on the newest base, features too; home kept"},
			{"--verbose", "show the whole output of a build, not the progress line"},
		},
		examples: []string{
			"vmchamp scratch",
			"vmchamp scratch try",
			"vmchamp scratch --recreate try",
		},
	},
	"stop": {
		usage: []string{"stop [name | dir]"},
		about: `Stops the project's machine: every program in it ends. All on its
disk stays, and vmchamp start starts it again.`,
		examples: []string{
			"vmchamp stop",
			"vmchamp stop myapp",
			"vmchamp stop ~/src/app",
		},
	},
	"pull": {
		usage: []string{"pull [name | dir]"},
		about: `Fetches the work of a cloned project's machine into the project's
repo: its branches as <name>-<id>/<branch>, what is not committed
as <name>-<id>/wip. It merges nothing.`,
		examples: []string{
			"vmchamp pull",
			"vmchamp pull myapp",
			"vmchamp pull ~/src/app",
		},
	},
	"rm": {
		usage: []string{"rm [options] [name | dir]..."},
		about: `Removes the project's machine, settings, network rules, home on the
host, logs and ssh config entry. It asks first. The image stays.`,
		opts: [][2]string{
			{"--all", "every project and scratch machine that has no machine"},
			{"--leftovers", "only what is left of projects that are gone"},
			{"--force", "do not pull a cloned project's work first"},
			{"-y, --yes", "remove without asking, for scripts"},
		},
		examples: []string{
			"vmchamp rm",
			"vmchamp rm myapp ~/src/old",
			"vmchamp rm --leftovers",
			"vmchamp rm --all",
		},
	},
	"move": {
		usage: []string{"move [options] <name | dir> <new dir>"},
		about: `Moves the project's directory to a new path on this host, and with
it what vmchamp keeps of the project by that path: its settings,
network rules, home on the host and logs. A stopped machine is made
anew at the next start; a running one is refused.`,
		examples: []string{
			"vmchamp move myapp ~/src/myapp",
			"vmchamp move ~/old/app ~/src/app",
		},
	},
	"ls": {
		usage: []string{"ls [options]"},
		about: `Lists the machines of all projects and the scratch ones: the name,
which is also the ssh host, the state and the project directory.`,
		opts: [][2]string{
			{"--scratch", "only the scratch machines"},
		},
		examples: []string{
			"vmchamp ls",
			"vmchamp ls --scratch",
			"vmchamp unattended ls",
		},
	},
	"status": {
		usage: []string{"status [options] [name | dir]"},
		about: `Shows the project's machine: its state, its settings, what it uses,
and each problem with what to do. It changes nothing. It exits 1 if
something fails.`,
		opts: [][2]string{
			{"--verbose", "also the empty lines and where the project's files are"},
			{"--ssh-config", "only print the running machine's ssh config entry"},
		},
		examples: []string{
			"vmchamp status",
			"vmchamp status myapp",
			"vmchamp status --verbose",
			"vmchamp status --ssh-config",
		},
	},
	"self": {
		usage: []string{"self <command> [options]"},
		about: `vmchamp itself: what it needs on this host, its settings and its
upgrade. It works outside a project too.`,
		// cmds and descs: selfCmds (self.go)
		examples: []string{
			"vmchamp self status",
			"vmchamp self status --verbose",
			"vmchamp self upgrade --check",
			"vmchamp self config user",
			"vmchamp self rebuild",
			"vmchamp self repair",
		},
	},
	"self upgrade": {
		usage: []string{"self upgrade [--check]"},
		about: `Installs the newest vmchamp release in place of this one. It takes
only a newer release, signed with the key built into vmchamp.`,
		examples: []string{
			"vmchamp self upgrade --check",
			"vmchamp self upgrade",
			"sudo vmchamp self upgrade",
		},
	},
	"self status": {
		usage: []string{"self status [--verbose]"},
		about: `Checks the host for vmchamp: KVM, the tools, every engine, disk use,
all machines and what gone projects left. Each problem comes with
what to do. It exits 1 if something fails.`,
		examples: []string{
			"vmchamp self status",
			"vmchamp self status --verbose",
		},
	},
	"self rebuild": {
		usage: []string{"self rebuild [--verbose] [distro ...]"},
		about: `Build the bases anew with the packages of the day, for every project
with a machine; with distros named, only theirs. No machine changes:
each start then asks.`,
		examples: []string{
			"vmchamp self rebuild",
			"vmchamp self rebuild fedora",
			"vmchamp self rebuild debian fedora",
		},
	},
	"self repair": {
		usage: []string{"self repair [--yes]"},
		about: `Set up vmchamp's own parts anew: the vm tools, the ssh Include, the
builder vm, what killed builds left. Never a machine or a project.`,
		examples: []string{
			"vmchamp self repair",
			"vmchamp self repair --yes",
		},
	},
	"self uninstall": {
		usage: []string{"self uninstall [--stop] [--keep-homes] [--yes]"},
		about: `Remove everything vmchamp keeps on this host: machines, images, caches,
settings, homes, its ssh files. It shows what goes and asks first.`,
		examples: []string{
			"vmchamp self uninstall",
			"vmchamp self uninstall --keep-homes",
			"vmchamp self uninstall --stop --yes",
		},
	},
	"logs": {
		usage: []string{"logs [options] [name | dir]"},
		about: `Shows the project's logs on the host: build, bridge and, on vm,
console and the builder's. Without an option, the end of each.`,
		opts: [][2]string{
			{"--build", "only the last build of the image, in whole"},
			{"--bridge", "only what the machine asked of the host, in whole"},
			{"--console", "only the vm's serial console, in whole"},
			{"--builder", "only the vm builder's serial console, in whole"},
			{"--builder-net", "only the vm builder's network helper, in whole"},
			{"--bootstrap", "only the last bootstrap of the vm builder, in whole"},
			{"--bootstrap-net", "only the last bootstrap's network helper, in whole"},
			{"-f, --follow", "the end, then new lines, until Ctrl+C"},
			{"--path", "only print the paths of the logs"},
			{"--raw", "with a log asked for: its bytes as they are"},
		},
		examples: []string{
			"vmchamp logs",
			"vmchamp logs --build",
			"vmchamp logs -f",
			"vmchamp logs --console --raw | less -R",
		},
	},
	"setup": {
		usage: []string{"setup [name | dir]"},
		about: `Asks the project's settings again, proposing the saved ones: name,
backend, Linux, sizes, network, features and more. The next start
applies them.`,
		examples: []string{
			"vmchamp setup",
			"vmchamp setup myapp",
			"vmchamp setup ~/src/app",
		},
	},
	"features": {
		usage: []string{
			"features [--names]",
			"features <command> <name> [options]",
		},
		about: `Lists the features there are: vmchamp's built-in ones and yours.
Features install software into machines; setup picks a project's.`,
		cmds:  featuresCommands,
		descs: subDescs(featuresCommands, featuresSubDescs),
		opts: [][2]string{
			{"--names", "only the names, one per line, for scripts"},
		},
		examples: []string{
			"vmchamp features",
			"vmchamp features new mytools",
			"vmchamp features test docker",
		},
	},
	"features new": {
		usage: []string{"features new <name> [--from FEATURE]"},
		about: `Makes your own feature from a template, as
~/.config/vmchamp/features/<name>.toml, and opens it in the editor.
--from starts it as a copy of FEATURE instead. When the editor
closes, it checks the file.`,
		opts: [][2]string{
			{"--from FEATURE", "a copy of FEATURE, built-in or yours, to extend"},
		},
		examples: []string{
			"vmchamp features new mytools",
			"vmchamp features new mydocker --from docker",
			"EDITOR=nano vmchamp features new mytools",
		},
	},
	"features edit": {
		usage: []string{"features edit <name>"},
		about: `Opens your feature in $VISUAL or $EDITOR, else vi, and checks it
when the editor closes. Built-in features cannot be edited.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp features edit mytools",
			"VISUAL=nano vmchamp features edit mytools",
		},
	},
	"features rm": {
		usage: []string{"features rm <name>"},
		about: `Removes your feature, after asking. It names the projects that still
have it: they fail to start until setup takes it out.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp features rm mytools",
		},
	},
	"features test": {
		usage: []string{"features test <name> [options]"},
		about: `Installs the feature, built-in or yours, in throwaway layers on each
Linux, as a start would, and shows a table of the results.`,
		opts: [][2]string{
			{"--container", "in containers, the default"},
			{"--vm", "in VMs"},
			{"--all", "in containers and VMs"},
			{"--distro LIST", "the Linuxes, by name, comma-separated, or all"},
		},
		examples: []string{
			"vmchamp features test docker",
			"vmchamp features test mytools --vm",
			"vmchamp features test docker --distro debian,alma9",
			"vmchamp features test mytools --all --distro all",
		},
	},
	"self config": {
		usage: []string{
			"self config [<key> [<value>] | --unset <key>]",
			"self config edit",
		},
		about: `vmchamp's own settings, for every project, in ~/.config/vmchamp/config.
Without a key it lists every key with its value.`,
		cmds:  []string{"edit"},
		descs: []string{"open the file in the editor"},
		opts: [][2]string{
			{"--unset KEY", "set the key back to its default"},
		},
		examples: []string{
			"vmchamp self config",
			"vmchamp self config user",
			"vmchamp self config user champ",
			"vmchamp self config --unset user",
		},
	},
	"self config edit": {
		usage: []string{"self config edit"},
		about: `Opens vmchamp's config file in $VISUAL or $EDITOR, else vi. When the
editor closes, it says what does not read and what a change means.`,
		opts: [][2]string{},
		examples: []string{
			"vmchamp self config edit",
			"VISUAL=nano vmchamp self config edit",
		},
	},
	"network": {
		usage: []string{
			"network [name | dir]",
			"network MODE [--for DURATION] [name | dir]",
		},
		about: `Shows or changes the network mode of the project's machine: all,
internet, filtered or closed. It asks nothing, so scripts can use it.`,
		opts: [][2]string{
			{"--for DURATION", "only for a while, 1m to 24h, then back to its own mode"},
		},
		examples: []string{
			"vmchamp network",
			"vmchamp network filtered",
			"vmchamp network internet --for 10m",
			"vmchamp network closed myapp",
		},
	},
	"skill": {
		usage: []string{"skill [--machine]"},
		about: `Prints the Agent Skill, a SKILL.md, for an AI agent on this host that
drives vmchamp. It comes with this vmchamp, so it matches it.`,
		opts: [][2]string{
			{"--machine", "print the skill for agents inside a machine instead"},
		},
		examples: []string{
			"vmchamp skill",
			"vmchamp skill > ~/.claude/skills/vmchamp/SKILL.md",
			"vmchamp skill --machine",
		},
	},
	"completion": {
		usage: []string{
			"completion <shell>",
			"completion --install [shell]",
			"completion --uninstall [shell]",
		},
		about: `Prints the completion script for bash, zsh or fish. It completes
commands, options, machine names and network rules. --install sets it
up for your shell ($SHELL) or the one given: each new shell then loads
it from the vmchamp in PATH.`,
		examples: []string{
			"vmchamp completion --install",
			"vmchamp completion --install zsh",
			"vmchamp completion --uninstall",
			"source <(vmchamp completion bash)",
		},
	},
	"unattended": {
		usage: []string{"unattended <command> [options] [name | dir]"},
		about: `Commands for programs: agents, scripts and CI. They ask nothing,
change nothing and print JSON.`,
		cmds: []string{"status", "ls", "blocked", "groups", "filter", "self status"},
		descs: []string{
			"the project's machine",
			"the machines of all projects and the scratch ones",
			"what network mode filtered refused",
			"the groups the network rules may use",
			"the network rules",
			"vmchamp self status",
		},
		examples: []string{
			"vmchamp unattended status",
			"vmchamp unattended ls",
			"vmchamp unattended blocked --recent",
			"vmchamp unattended self status",
		},
	},
	"unattended status": {
		usage: []string{"unattended status [name | dir]"},
		about: `Prints the project's machine as JSON, seen from the host. It only
looks: it makes, locks and changes nothing.`,
		examples: []string{
			"vmchamp unattended status",
			"vmchamp unattended status myapp",
		},
	},
	"unattended ls": {
		usage: []string{"unattended ls [--scratch]"},
		about: `Prints the machines of all projects and the scratch ones as JSON,
as vmchamp ls lists them. It only looks.`,
		opts: [][2]string{
			{"--scratch", "only the scratch machines"},
		},
		examples: []string{
			"vmchamp unattended ls",
			"vmchamp unattended ls --scratch",
		},
	},
	"unattended blocked": {
		usage: []string{"unattended blocked [options] [name | dir]"},
		about: `Prints what network mode filtered refused, as JSON, with the rule
line that would allow each target. It only looks.`,
		opts: [][2]string{
			{"--recent", "sort by last seen, not by count"},
			{"--since DURATION", "only targets seen within it, as 1h or 30m"},
			{"--kind KIND", "only targets refused as KIND: dns, tcp, udp or icmp"},
			{"--events", "also the refusals one by one, the last 10000"},
		},
		examples: []string{
			"vmchamp unattended blocked",
			"vmchamp unattended blocked --recent --since 1h",
			"vmchamp unattended blocked --events",
		},
	},
	"unattended groups": {
		usage: []string{"unattended groups [@group ...] [name | dir]"},
		about: `Prints the groups the project's network rules may use, as JSON.
With @group only those; a name group then also with the addresses
the running machine gave its names. It only looks.`,
		examples: []string{
			"vmchamp unattended groups",
			"vmchamp unattended groups @debian",
			"vmchamp unattended groups @debian @github myapp",
		},
	},
	"unattended filter": {
		usage: []string{"unattended filter [name | dir]"},
		about: `Prints the project's network rules as JSON: the rules with their
comments, the timed rules, errors and warnings. It only looks.`,
		examples: []string{
			"vmchamp unattended filter",
			"vmchamp unattended filter myapp",
		},
	},
	"unattended self status": {
		usage: []string{"unattended self status"},
		about: `Prints vmchamp self status as JSON, with every item, the fine ones
too. It only looks.`,
		examples: []string{
			"vmchamp unattended self status",
		},
	},
	"help": {
		usage: []string{"help [command [subcommand ...]]"},
		about: `Shows the help. Every command has two pages. vmchamp X --help is
the short page of command X. vmchamp help X is its full page, in a
pager in a terminal. vmchamp help X SUB opens it at the section of
its subcommand SUB. vmchamp help alone is the overview of all
commands.`,
		examples: []string{
			"vmchamp help",
			"vmchamp start --help",
			"vmchamp help start",
			"vmchamp help filter add",
			"vmchamp help help",
		},
	},
	"apparmor-profile": {
		usage: []string{"apparmor-profile"},
		about: `Prints the AppArmor profile that lets vmchamp's virtiofsd sandbox
itself, on hosts whose AppArmor restricts user namespaces, as Ubuntu
23.10 and later.`,
		examples: []string{
			"vmchamp apparmor-profile",
			"vmchamp apparmor-profile | sudo tee /etc/apparmor.d/vmchamp-virtiofsd",
		},
	},
	"fork": {
		usage: []string{"fork [options] <name | dir> <[user@]host:dir>"},
		about: `Copies the project to another host over ssh: its directory, its
home, settings, network rules and the global groups and own features
they use. vmchamp start there builds the machine anew. The project
here stays as it is. A preview, hidden from the overview.`,
		examples: []string{
			"vmchamp fork myapp me@desktop:~/src/myapp",
			"vmchamp fork --no-dir ~/src/app desktop:src/app",
		},
	},
}

// pageNames are the names of all pages, in order: each command of the
// overview, help, then the hidden ones, each followed by its subcommands.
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

// parentPage is the page whose Commands list name, "" for a command.
func parentPage(name string) string {
	for p := name; strings.Contains(p, " "); {
		p = p[:strings.LastIndex(p, " ")]
		if _, ok := pages[p]; ok {
			return p
		}
	}
	return ""
}

// helpName is the page that command name with args asks for: name,
// or one of its subcommands' as far as the words of args name one.
// Options and what follows -- do not count.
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

// helpFirst is args of command name, with --help before the words of a
// subcommand (self --help status) moved after them: so that the
// subcommand prints its page, with its options.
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

// filterHelp prints the page that vmchamp filter args asks for and
// exits, if they ask for help: filter's, a subcommand's, or a groups
// subcommand's. All of them list their options themselves.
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

// writeHead writes the part of page p that the short page and the
// full page share: all but the More line.
func writeHead(w io.Writer, p page) {
	for i, u := range p.usage {
		head := "Usage:"
		if i > 0 {
			head = "      "
		}
		fmt.Fprintf(w, "%s vmchamp %s\n", ui.Bold(head), u)
	}
	fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(p.about))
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

// writeOptions writes opts, and -h, --help last.
func writeOptions(w io.Writer, opts [][2]string) {
	writeColumn(w, "Options:", append(slices.Clone(opts), [2]string{"-h, --help", "show this help"}))
}

// writeColumn writes rows under title: the first of each in a column,
// the second after it, on more lines if it has more.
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

// writePage writes the short page of name.
func writePage(w io.Writer, name string, p page) {
	writeHead(w, p)
	fmt.Fprintf(w, "\n%s vmchamp help %s\n", ui.Bold("More:"), name)
}

// fullPage is the full page of command name: the short page's
// content, the details (helptext), a section per subcommand, and where
// there is more. line is the line, counted from 1, where the section of
// subcommand at starts; 0 for none.
func fullPage(name string, p page, at string) (text string, line int) {
	var b strings.Builder
	writeHead(&b, p)
	for _, s := range helpSections(name) {
		sub := name + " " + s.head
		if _, ok := pages[sub]; !ok {
			fmt.Fprintf(&b, "\n%s\n%s\n", ui.Bold(s.head), s.body)
			continue
		}
		b.WriteString("\n")
		if s.head == at {
			line = strings.Count(b.String(), "\n") + 1
		}
		fmt.Fprintf(&b, "%s\n%s", ui.Bold("vmchamp "+sub), subHead(sub))
		intro, parts := subSections(s.body)
		if intro != "" {
			fmt.Fprintf(&b, "\n%s\n", intro)
		}
		for _, ps := range parts {
			fmt.Fprintf(&b, "\n%s\n%s\n", ui.Bold(ps.head), ps.body)
		}
	}
	fmt.Fprintf(&b, "\n%s vmchamp help\n", ui.Bold("More:"))
	return b.String(), line
}

// subHead is the part of subcommand name's short page that its section
// in its command's full page starts with: all but the More line. A
// page without options of its own lists those of its flag set.
func subHead(name string) string {
	p := pages[name]
	if fl := subFlags[name]; p.opts == nil && fl != nil {
		p.opts = flagOpts(name, fl())
	}
	var b strings.Builder
	writeHead(&b, p)
	return b.String()
}

// subFlags are the flag sets of the subcommands whose pages take their
// options from them, by the page's name (self's: init in self.go).
var subFlags = map[string]func() *flag.FlagSet{}

// commandPage is the command whose full page has the section of page
// name: its first word.
func commandPage(name string) string {
	cmd, _, _ := strings.Cut(name, " ")
	return cmd
}

//go:embed helptext/*.txt
var helpFiles embed.FS

// helpFile is the file of the details of command name.
func helpFile(name string) string {
	return "helptext/" + name + ".txt"
}

// helpSection is a part of a full page's details: a heading and its
// text.
type helpSection struct{ head, body string }

// helpSections are the details of command name: its helptext file in
// sections (a line "# Heading" starts one; "# sub" the section of its
// subcommand sub, after the command's own), with the parts vmchamp
// knows put in: {{repo-hosts}} the package mirrors of each Linux,
// {{config-keys}} the keys of config, {{skill-dir}} where the
// machine's skill is.
func helpSections(name string) []helpSection {
	b, err := helpFiles.ReadFile(helpFile(name))
	if err != nil {
		panic(err) // a page without its file: the tests catch it
	}
	text := strings.NewReplacer("{{repo-hosts}}", repoHostsHelp(), "{{config-keys}}", configKeysHelp(),
		"{{skill-dir}}", plan.SkillDir).Replace(strings.TrimRight(string(b), "\n"))
	return splitSections(text, "# ")
}

// subSections splits the body of a subcommand's section: the text
// before its first "## Heading" line, and its parts.
func subSections(body string) (intro string, parts []helpSection) {
	intro, rest, _ := strings.Cut("\n"+body, "\n## ")
	if rest != "" {
		parts = splitSections("## "+rest, "## ")
	}
	return strings.Trim(intro, "\n"), parts
}

// splitSections splits text at the lines that start with mark.
func splitSections(text, mark string) []helpSection {
	var out []helpSection
	for _, sec := range strings.Split("\n"+text, "\n"+mark)[1:] {
		head, body, _ := strings.Cut(sec, "\n")
		out = append(out, helpSection{head, strings.Trim(body, "\n")})
	}
	return out
}

// helpMarkdown is docs/help/<name>.md for command name: head, the short
// page's content as plain text, then the details, each section a
// heading and its text as it is, preformatted, each subcommand's
// section as its page's content and its parts, then More as a link.
func helpMarkdown(name, head string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# vmchamp %s\n\n", name)
	fmt.Fprintf(&b, "<!-- Generated by go generate ./cmd/vmchamp from the pages in cmd/vmchamp/helppages.go and %s: edit those, not this file. -->\n", "cmd/vmchamp/"+helpFile(name))
	fmt.Fprintf(&b, "\n```text\n%s\n```\n", strings.Trim(head, "\n"))
	for _, s := range helpSections(name) {
		sub := name + " " + s.head
		if _, ok := pages[sub]; !ok {
			fmt.Fprintf(&b, "\n## %s\n\n```text\n%s\n```\n", s.head, s.body)
			continue
		}
		fmt.Fprintf(&b, "\n## vmchamp %s\n\n```text\n%s\n```\n", sub, strings.Trim(subHead(sub), "\n"))
		intro, parts := subSections(s.body)
		if intro != "" {
			fmt.Fprintf(&b, "\n```text\n%s\n```\n", intro)
		}
		for _, ps := range parts {
			fmt.Fprintf(&b, "\n### %s\n\n```text\n%s\n```\n", ps.head, ps.body)
		}
	}
	fmt.Fprintf(&b, "\nMore: [vmchamp help](README.md)\n")
	return b.String()
}

// helpComplete completes vmchamp help: the commands of the overview
// (and their other names), then after a command its subcommands.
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
