package main

import (
	"context"
	"flag"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// Shell completion: vmchamp completion bash|zsh|fish prints a script for
// that shell. The scripts are generated from compCommands, so they always
// match the real commands and options.

// compCommand is a command as completion sees it.
type compCommand struct {
	name    string
	summary string     // one line, shown by zsh and fish
	flags   []compFlag // without -h/--help: every generator adds --help itself
	args    []string   // fixed candidates for positional arguments, if any
	// target: the positional may be a directory; names: the arguments of
	// vmchamp for the machine names it may also be ("" for none; see
	// namesCommand), lines of name, tab, description.
	target bool
	names  string
	// multi: every positional is one of them, not only the first; the
	// scripts then run names with the words after the command
	// (givenNamesCommand), so a name given already is not offered again.
	multi bool
	// optsAfter: its options also after the positionals (network
	// internet --for 10m); else zsh and fish offer them only before.
	optsAfter bool
	// subNames: the arguments of vmchamp for the candidates of the
	// second positional, after one of args (features edit <name>), as
	// names gives them.
	subNames string
	// descs: descriptions of candidates in args and of option values,
	// shown by every shell (bash: see bashCompletion).
	descs map[string]string
	// dynamic: the arguments of vmchamp that complete everything after
	// the command, options too (vmchamp internal complete filter, see
	// runComplete), given the words after the command, the last the one
	// completed; its lines are candidate, tab, description. Then the
	// fields above but name and summary are not used.
	dynamic string
}

// topOptions are vmchamp's own options, completed as the first word
// only (zsh and fish name them in their scripts too).
var topOptions = []string{"--help", "--version"}

// machineNames and scratchNames are the arguments for the names of all
// machines and of the scratch ones, featureNames for those of the
// features: lines of name, tab, description (vmchamp internal complete, see
// runComplete).
const (
	machineNames = "internal complete machines"
	scratchNames = "internal complete scratch"
	featureNames = "internal complete features"
)

// featuresSubDescs describe the subcommands of features.
var featuresSubDescs = map[string]string{
	"new":  "make your own feature from a template",
	"edit": "open your feature in the editor",
	"rm":   "remove your feature",
	"test": "install it in throwaway layers on each Linux",
}

// compExe is the vmchamp the scripts run for the names: the one that
// printed them, so it works when vmchamp is not on PATH; a var for tests.
var compExe = func() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "vmchamp"
}()

// namesCommand is the shell command the scripts run for the names that
// args (a compCommand's names) asks for. bash, zsh and fish all read it.
func namesCommand(args string) string {
	return shq.Quote(compExe) + " " + args + " 2>/dev/null"
}

// givenNamesCommand is namesCommand for a multi command: words are the
// shell words for the words after the command, the last the one
// completed; vmchamp leaves out the names among the others (notGiven).
func givenNamesCommand(args, words string) string {
	return shq.Quote(compExe) + " " + args + " " + words + " 2>/dev/null"
}

// dynamicCommand is the shell words that run vmchamp for the
// candidates of a dynamic command (compCommand.dynamic), without the
// words typed (the script adds them).
func dynamicCommand(args string) string {
	return shq.Quote(compExe) + " " + args
}

// compFlag is an option of a command, completed as --name.
type compFlag struct {
	name    string
	usage   string   // on one line: the lines of the flag's usage, joined with spaces
	boolean bool     // false: takes a value (--name <value>)
	values  []string // fixed candidates of the value, if any (else files)
	// valueNames: the arguments of vmchamp for the candidates of the
	// value, as compCommand.names gives them (features new --from).
	valueNames string
}

// compShells maps a shell to its script generator. Every generator writes a
// complete script that completes commands, the options of each command
// (plus --help), and args as positional candidates (help <command>,
// completion <shell>).
var compShells = map[string]func(w io.Writer, cmds []compCommand) error{
	"bash": bashCompletion,
	"zsh":  zshCompletion,
	"fish": fishCompletion,
}

// compCommands returns all commands, in the order of the overview,
// including help and completion.
func compCommands() []compCommand {
	var cmds []compCommand
	for _, d := range docs {
		c := compCommand{name: d.name, summary: d.summary}
		commandFlags(d.name).VisitAll(func(f *flag.Flag) {
			if f.Usage == "" {
				return // a short name of another (rm -y)
			}
			usage := strings.Join(strings.Fields(f.Usage), " ")
			c.flags = append(c.flags, compFlag{name: f.Name, usage: usage, boolean: isBool(f)})
		})
		switch d.name {
		case "completion":
			c.args = slices.Sorted(maps.Keys(compShells))
		case "features":
			c.args, c.subNames, c.descs = featuresCommands, featureNames, featuresSubDescs
			c.optsAfter = true // features test build --vm --distro all
			for i := range c.flags {
				switch c.flags[i].name {
				case "distro":
					c.flags[i].values = distroValues()
				case "from":
					c.flags[i].valueNames = featureNames
				}
			}
		}
		switch u := pages[d.name].usage[0]; {
		case d.name == "filter":
			// Its own completion (filterComplete), the machine too.
		case strings.HasSuffix(u, " [NAME | DIR]"), strings.HasSuffix(u, " [NAME | DIR]..."):
			// stop takes a dir too, but only a machine can stop.
			c.target, c.names = d.name != "stop", machineNames
			c.multi = strings.HasSuffix(u, "...")
		case strings.HasSuffix(u, " [NAME]"):
			c.names = scratchNames
		}
		if d.name == "network" {
			// The mode or the machine: only the first word is completed.
			c.args, c.target, c.names = networkModes, true, machineNames
			c.descs = maps.Clone(networkModeDescs)
			c.optsAfter = true
			for i := range c.flags {
				if c.flags[i].name == "for" {
					c.flags[i].values = networkForValues
				}
			}
			for _, d := range networkForValues {
				c.descs[d] = "this mode for " + d + ", then back to its own"
			}
		}
		if d.name == "filter" {
			// Rules, groups, ports: what is typed and the project's
			// groups decide (filterComplete).
			c.dynamic = "internal complete filter"
		}
		if d.name == "self" {
			// Its commands, then each one's options and arguments
			// (selfComplete): self config's keys, then a key's values.
			c.dynamic = "internal complete self"
		}
		cmds = append(cmds, c)
	}
	// An alias completes as its command does.
	for _, a := range slices.Sorted(maps.Keys(aliases)) {
		i := slices.IndexFunc(cmds, func(c compCommand) bool { return c.name == aliases[a] })
		c := cmds[i]
		c.name, c.summary = a, "same as "+aliases[a]
		cmds = append(cmds, c)
	}
	// help X is X --help: it takes the commands, then their
	// subcommands (helpComplete).
	return append(cmds, compCommand{name: "help", summary: "show a command's help", dynamic: "internal complete help"})
}

// distroValues are the values completion offers for features test
// --distro: each Linux by name, and all.
func distroValues() []string {
	var vs []string
	for _, d := range allDistros() {
		vs = append(vs, d.Name)
	}
	return append(vs, "all")
}

// configCands are self config's first arguments: the keys, then
// edit, each described.
func configCands() []cand {
	var cs []cand
	for _, k := range config.Keys {
		cs = append(cs, cand{k.Name, k.Description})
	}
	return append(cs, cand{"edit", "open the file in the editor"})
}

// commandFlags returns the flag set of command name, as the command itself
// builds it.
func commandFlags(name string) *flag.FlagSet {
	switch name {
	case "start", "scratch":
		return startFlags(name)
	case "status":
		fl, _, _ := statusFlags()
		return fl
	case "rm":
		fl, _, _, _, _ := rmFlags()
		return fl
	case "ls":
		fl, _ := lsFlags()
		return fl
	case "logs":
		fl, _, _, _, _ := logsFlags()
		return fl
	case "filter":
		fl, _ := filterFlags()
		return fl
	case "network":
		fl, _ := networkFlags()
		return fl
	case "features":
		fl, _ := featuresFlags()
		return fl
	case "skill":
		fl, _ := skillFlags()
		return fl
	case "move":
		fl, _ := moveFlags()
		return fl
	case "fork":
		_, fl := forkFlags()
		return fl
	case "completion":
		fl, _, _ := completionFlags()
		return fl
	case "self":
		// Its commands', all in one (a name once).
		fl := newFlags("self")
		for _, sc := range selfCmds {
			sc.flags().VisitAll(func(f *flag.Flag) {
				if fl.Lookup(f.Name) == nil {
					fl.Var(f.Value, f.Name, f.Usage)
				}
			})
		}
		return fl
	}
	return newFlags(name)
}

// completionFlags returns the flag set of completion and its
// --install and --uninstall.
func completionFlags() (fl *flag.FlagSet, install, uninstall *bool) {
	fl = newFlags("completion")
	install = fl.Bool("install", false, "install it for $SHELL, or for SHELL")
	uninstall = fl.Bool("uninstall", false, "remove what --install installed")
	return fl, install, uninstall
}

// completion prints the completion script for the shell it is given,
// or installs or uninstalls it (compInstall, compUninstall).
func completion(ctx context.Context, args []string) error {
	fl, install, uninstall := completionFlags()
	args = parseInterspersed(fl, args)
	shells := strings.Join(slices.Sorted(maps.Keys(compShells)), ", ")
	switch {
	case *install && *uninstall:
		commandError(fl.Name(), "--install or --uninstall, not both")
	case len(args) == 0 && !*install && !*uninstall:
		commandError(fl.Name(), "which shell? One of %s", shells)
	case len(args) > 1:
		commandError(fl.Name(), "unexpected arguments %q", args[1:])
	}
	var shell string
	if len(args) == 1 {
		shell = args[0]
	} else {
		sh, err := detectShell()
		if err != nil {
			commandError(fl.Name(), "%s", err)
		}
		shell = sh
	}
	gen, ok := compShells[shell]
	if !ok {
		commandError(fl.Name(), "unknown shell %q, one of %s", shell, shells)
	}
	if *install || *uninstall {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if *install {
			return compInstall(ctx, os.Stdout, home, shell)
		}
		return compUninstall(ctx, os.Stdout, home, shell)
	}
	return gen(os.Stdout, compCommands())
}
