package main

import (
	"context"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/settings"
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
// machines and of the scratch ones: lines of name, tab, description
// (vmchamp internal complete, see runComplete).
const (
	machineNames = "internal complete machines"
	scratchNames = "internal complete scratch"
)

// featuresSubDescs describe the subcommands of features.
var featuresSubDescs = map[string]string{
	"add":    "add features to the project",
	"rm":     "remove features from the project",
	"new":    "make your own feature from a template",
	"edit":   "open your feature in the editor",
	"delete": "delete your feature",
	"test":   "install it in throwaway layers on each Linux",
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
		}
		switch u := pages[d.name].usage[0]; {
		case d.name == "filter", d.name == "features":
			// Its own completion (filterComplete, featuresComplete),
			// the machine too.
		case strings.HasSuffix(u, " [NAME | DIR]"), strings.HasSuffix(u, " [NAME | DIR]..."):
			// stop takes a dir too, but only a machine can stop.
			c.target, c.names = d.name != "stop", machineNames
			c.multi = strings.HasSuffix(u, "...")
		case strings.Contains(u, " (NAME | DIR) "):
			// move: the project first; what follows is not completed.
			c.target, c.names = true, machineNames
		case strings.HasSuffix(u, " [NAME]"):
			c.names = scratchNames
		}
		if d.name == "network" {
			// The mode or the machine: only the first word is completed.
			c.args, c.target, c.names = networkModes, true, machineNames
			c.descs = maps.Clone(networkModeDescs)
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
		if d.name == "features" {
			// Its commands, then each one's options and names: add
			// the features the project has not, rm its own
			// (featuresComplete).
			c.dynamic = "internal complete features"
		}
		if d.name == "setup" {
			// KEY=VALUE pairs, then a key's values; the machine or
			// directory (setupComplete).
			c.dynamic = "internal complete setup"
		}
		if d.name == "self" {
			// Its commands, then each one's options and arguments
			// (selfComplete): self config's keys, then a key's values.
			c.dynamic = "internal complete self"
		}
		if d.name == "move" {
			// The machine or directory, then the new directory; after
			// --relink the projects whose directory is gone
			// (moveComplete).
			c.dynamic = "internal complete move"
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

// kvKey is a key of KEY=VALUE arguments (setup, self config) for the
// completion: its description, its values (nil: free text), whether the
// value is a list by commas (features), and the value saved now (nil or
// "": none), offered first.
type kvKey struct {
	name, desc string
	values     func() []string
	list       bool
	current    func() string
}

// kvCands are the candidates for cur, a KEY=VALUE argument of keys:
// before an = each key not among given yet, as KEY= (no space after it);
// after it, KEY=value for each of the key's values, the current one
// first (described so), of a list the values not in it yet after the
// commas typed.
func kvCands(cur string, given []string, keys []kvKey) []cand {
	k, v, ok := strings.Cut(cur, "=")
	var cs []cand
	if !ok {
		for _, key := range keys {
			if !slices.ContainsFunc(given, func(g string) bool { return strings.HasPrefix(g, key.name+"=") }) {
				cs = append(cs, cand{key.name + "=", key.desc})
			}
		}
		return cs
	}
	i := slices.IndexFunc(keys, func(key kvKey) bool { return key.name == k })
	if i < 0 || keys[i].values == nil {
		return nil
	}
	pre := k + "="
	var have []string
	if keys[i].list {
		if j := strings.LastIndexByte(v, ','); j >= 0 {
			pre += v[:j+1]
			have = strings.Split(v[:j], ",")
		}
	}
	var now string
	if keys[i].current != nil {
		if now = keys[i].current(); now != "" {
			cs = append(cs, cand{pre + now, "current"})
		}
	}
	for _, val := range keys[i].values() {
		if val != now && !slices.Contains(have, val) && !(len(have) > 0 && val == "none") {
			cs = append(cs, cand{pre + val, ""})
		}
	}
	return cs
}

// setupComplete writes the candidates for setup WORD... (the words after
// setup, the last the one completed): --help; a word like a path the
// directories; else KEY= for each key not given yet, after KEY= its
// values, and while no project is given the machines.
func setupComplete(ctx context.Context, w io.Writer, words []string) {
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	switch {
	case strings.HasPrefix(cur, "-"):
		cs = []cand{{"--help", "show help"}}
		return
	case strings.Contains(cur, "/") || strings.HasPrefix(cur, ".") || strings.HasPrefix(cur, "~"):
		cs = dirCands(cur)
		return
	}
	var h *settings.Host
	host := func() settings.Host {
		if h == nil {
			d := settings.DetectHost()
			h = &d
		}
		return *h
	}
	// The project: the word not a pair nor a flag, else the current
	// directory.
	var arg string
	i := slices.IndexFunc(prev, func(a string) bool { return !pairRe.MatchString(a) && !strings.HasPrefix(a, "-") })
	if i >= 0 {
		arg = prev[i]
	}
	var keys []kvKey
	for _, k := range settings.SetupKeys() {
		keys = append(keys, kvKey{name: k, desc: settings.KeyHelp(k), list: k == "features",
			values:  func() []string { return settings.KeyValues(host(), k) },
			current: func() string { return settings.CurrentValue(savedSettings(ctx, arg), k) }})
	}
	cs = kvCands(cur, prev, keys)
	if !strings.Contains(cur, "=") && i < 0 {
		cs = append(cs, machineCands(ctx, false)...)
	}
}

// savedSettings are the settings saved for the project arg names (as
// setup's: "" the current directory), nil if there are none or it is
// not found.
func savedSettings(ctx context.Context, arg string) *settings.Settings {
	p, err := findTarget(ctx, arg)
	if err != nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, _ := settings.Load(path)
	return s
}

// configKV are the keys of self config KEY=VALUE.
func configKV() []kvKey {
	var ks []kvKey
	for _, k := range config.Keys {
		ks = append(ks, kvKey{name: k.Name, desc: k.Description, values: func() []string { return k.Values }})
	}
	return ks
}

// dirCands are the directories cur, a path as typed (~ for the home),
// may complete to, each with a / at its end (no space after it).
func dirCands(cur string) []cand {
	home := homeDir()
	pat := cur
	if rest, ok := strings.CutPrefix(cur, "~"); ok && home != "" {
		pat = home + rest
	}
	ms, _ := filepath.Glob(globEscape(pat) + "*")
	var cs []cand
	hidden := strings.HasPrefix(filepath.Base(pat+"x"), ".") // typed a dot
	for _, m := range ms {
		if fi, err := os.Stat(m); err != nil || !fi.IsDir() || !hidden && strings.HasPrefix(filepath.Base(m), ".") {
			continue
		}
		if pat != cur {
			m = "~" + strings.TrimPrefix(m, home)
		}
		cs = append(cs, cand{m + "/", ""})
	}
	return cs
}

// globEscape is s with the glob characters of filepath.Match quoted.
func globEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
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
		fl, _, _ := moveFlags()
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
