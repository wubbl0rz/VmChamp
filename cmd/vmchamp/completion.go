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

// The completion scripts are generated from compCommands, so they always
// match the real commands and options.

type compCommand struct {
	name    string
	summary string     // shown by zsh and fish
	flags   []compFlag // without --help: every generator adds it
	args    []string   // fixed candidates for positional arguments
	// target: the positional may be a directory; names: the vmchamp args
	// that list machine names for it ("": none).
	target bool
	names  string
	// multi: every positional is a name, and names already given are not
	// offered again (givenNamesCommand).
	multi bool
	// descs describes candidates in args and option values.
	descs map[string]string
	// dynamic: vmchamp args that complete everything after the command,
	// options included (runComplete); all fields but name and summary are
	// then unused.
	dynamic string
}

// topOptions are completed as the first word only.
var topOptions = []string{"--help", "--version"}

// Args for vmchamp internal complete (runComplete).
const (
	machineNames = "internal complete machines"
	scratchNames = "internal complete scratch"
)

var featuresSubDescs = map[string]string{
	"add":    "add features to the project",
	"rm":     "remove features from the project",
	"new":    "make your own feature from a template",
	"edit":   "open your feature in the editor",
	"delete": "delete your feature",
	"test":   "install it in throwaway layers on each Linux",
}

// compExe is the vmchamp the scripts run: the one that printed them, so
// completion works when vmchamp is not on PATH, or completion --path (a
// package built elsewhere names where it installs vmchamp); a var for tests.
var compExe = func() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "vmchamp"
}()

func namesCommand(args string) string {
	return shq.Quote(compExe) + " " + args + " 2>/dev/null"
}

// givenNamesCommand passes the typed words so vmchamp can leave out names
// already given (notGiven).
func givenNamesCommand(args, words string) string {
	return shq.Quote(compExe) + " " + args + " " + words + " 2>/dev/null"
}

// dynamicCommand omits the typed words; the script appends them.
func dynamicCommand(args string) string {
	return shq.Quote(compExe) + " " + args
}

type compFlag struct {
	name    string
	usage   string   // joined onto one line
	boolean bool     // false: takes a value
	values  []string // fixed value candidates (nil: files)
}

var compShells = map[string]func(w io.Writer, cmds []compCommand) error{
	"bash": bashCompletion,
	"zsh":  zshCompletion,
	"fish": fishCompletion,
}

// compCommands returns all commands in overview order, aliases and help
// included.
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
		case d.name == "filter", d.name == "features", d.name == "secret":
			// Completed dynamically below.
		case strings.HasSuffix(u, " [NAME | DIR]"), strings.HasSuffix(u, " [NAME | DIR]..."):
			// stop takes a dir too, but only a machine can stop.
			c.target, c.names = d.name != "stop", machineNames
			c.multi = strings.HasSuffix(u, "...")
		case strings.Contains(u, " (NAME | DIR) "):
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
			c.dynamic = "internal complete filter"
		}
		if d.name == "features" {
			c.dynamic = "internal complete features"
		}
		if d.name == "setup" {
			c.dynamic = "internal complete setup"
		}
		if d.name == "self" {
			c.dynamic = "internal complete self"
		}
		if d.name == "move" {
			c.dynamic = "internal complete move"
		}
		if d.name == "secret" {
			c.dynamic = "internal complete secret"
		}
		cmds = append(cmds, c)
	}
	for _, a := range slices.Sorted(maps.Keys(aliases)) {
		i := slices.IndexFunc(cmds, func(c compCommand) bool { return c.name == aliases[a] })
		c := cmds[i]
		c.name, c.summary = a, "same as "+aliases[a]
		cmds = append(cmds, c)
	}
	return append(cmds, compCommand{name: "help", summary: "show a command's help", dynamic: "internal complete help"})
}

// distroValues are the candidates for features test --distro.
func distroValues() []string {
	var vs []string
	for _, d := range allDistros() {
		vs = append(vs, d.Name)
	}
	return append(vs, "all")
}

// kvKey is a KEY=VALUE key (setup, self config) for completion.
type kvKey struct {
	name, desc string
	values     func() []string // nil: free text
	list       bool            // comma-separated (features)
	current    func() string   // the saved value, offered first
}

// kvCands completes cur as KEY= for keys not given yet, or as KEY=value
// with the current value first; in a list, values already typed are skipped.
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

// setupComplete completes the last of words: a path, KEY=VALUE, or a
// machine while no project is given yet.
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
	// The project is the first word that is neither a pair nor a flag.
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

// savedSettings returns the project's saved settings, or nil.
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

func configKV() []kvKey {
	var ks []kvKey
	for _, k := range config.Keys {
		ks = append(ks, kvKey{name: k.Name, desc: k.Description, values: func() []string { return k.Values }})
	}
	return ks
}

// dirCands completes cur (~ allowed) to directories, each ending in / so
// the shell adds no space.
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

func globEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}

// commandFlags returns the flag set the command itself builds.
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
	case "secret":
		fl, _ := secretFlags()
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
		fl, _, _, _ := completionFlags()
		return fl
	case "self":
		// The union of its subcommands' flags.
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

func completionFlags() (fl *flag.FlagSet, install, uninstall *bool, path *string) {
	fl = newFlags("completion")
	install = fl.Bool("install", false, "install it for $SHELL, or for SHELL")
	uninstall = fl.Bool("uninstall", false, "remove what --install installed")
	path = fl.String("path", "", "the script runs the vmchamp at `FILE` (absolute)")
	return fl, install, uninstall, path
}

// completion prints, installs or uninstalls the script for a shell.
func completion(ctx context.Context, args []string) error {
	fl, install, uninstall, path := completionFlags()
	args = parseInterspersed(fl, args)
	shells := strings.Join(slices.Sorted(maps.Keys(compShells)), ", ")
	switch {
	case *install && *uninstall:
		commandError(fl.Name(), "--install or --uninstall, not both")
	case *path != "" && (*install || *uninstall):
		commandError(fl.Name(), "--path only when printing a script, not with --install or --uninstall")
	case *path != "" && !filepath.IsAbs(*path):
		commandError(fl.Name(), "--path %q is not absolute (e.g. /usr/bin/vmchamp)", *path)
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
	if *path != "" {
		compExe = filepath.Clean(*path)
	}
	return gen(os.Stdout, compCommands())
}
