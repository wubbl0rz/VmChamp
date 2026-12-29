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
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
)

// The completion scripts are generated from compCommands, so they always
// match the real commands and options.

type compCommand struct {
	name    string
	summary string     // shown by zsh and fish
	flags   []compFlag // without --help: every generator adds it
	args    []string   // fixed candidates for the first positional
	// descs describes candidates in args and option values.
	descs map[string]string
	// hidden: its words are completed, the command itself is not offered
	// (hiddenDocs).
	hidden bool
	// dynamic: vmchamp args that complete everything after the command,
	// options included (runComplete); all fields but name and summary are
	// then unused.
	dynamic string
}

// topOptions are completed as the first word only.
var topOptions = []string{"--help", "--version"}

// Args for vmchamp internal complete (runComplete) that complete the value
// of -m, --machine (machinesComplete).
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

// dynamicCommand omits the typed words; the script appends them.
func dynamicCommand(args string) string {
	return shq.Quote(compExe) + " " + args
}

type compFlag struct {
	name    string
	usage   string   // joined onto one line
	boolean bool     // false: takes a value
	values  []string // fixed value candidates (nil: files)
	// machine: the vmchamp args that complete the value (machineNames,
	// scratchNames; dynamic, given the words typed), with -m as its short
	// name; multi: it may be given more than once.
	machine string
	multi   bool
}

var compShells = map[string]func(w io.Writer, cmds []compCommand) error{
	"bash": bashCompletion,
	"zsh":  zshCompletion,
	"fish": fishCompletion,
}

// compCommands returns all commands in overview order, then fork (hidden)
// and the aliases.
func compCommands() []compCommand {
	var cmds []compCommand
	for _, d := range docs {
		c := compCommand{name: d.name, summary: d.summary}
		commandFlags(d.name).VisitAll(func(f *flag.Flag) {
			if f.Usage == "" {
				return // a short name of another (rm -y)
			}
			usage := strings.Join(strings.Fields(f.Usage), " ")
			cf := compFlag{name: f.Name, usage: usage, boolean: isBool(f)}
			if f.Name == "machine" && machineCommands[d.name] {
				cf.machine, cf.multi = machineNames, d.name == "rm" || d.name == "logs"
				if d.name == "scratch" {
					cf.machine = scratchNames
				}
			}
			c.flags = append(c.flags, cf)
		})
		switch d.name {
		case "completion":
			c.args = slices.Sorted(maps.Keys(compShells))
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
		if d.name == "start" {
			c.dynamic = "internal complete start"
		}
		if d.name == "scratch" {
			c.dynamic = scratchNames // KEY=VALUE and -m's scratch machines
		}
		if d.name == "self" {
			c.dynamic = "internal complete self"
		}
		if d.name == "auth" {
			c.dynamic = "internal complete auth"
		}
		if d.name == "move" {
			c.dynamic = "internal complete move"
		}
		if d.name == "mounts" {
			c.dynamic = "internal complete mounts"
		}
		cmds = append(cmds, c)
	}
	cmds = append(cmds, compCommand{name: "fork", hidden: true, dynamic: "internal complete fork"})
	for _, a := range slices.Sorted(maps.Keys(aliases)) {
		i := slices.IndexFunc(cmds, func(c compCommand) bool { return c.name == aliases[a] })
		c := cmds[i]
		c.name, c.summary = a, "same as "+aliases[a]
		cmds = append(cmds, c)
	}
	return cmds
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
	// dirs: the value is a list of host dirs (mounts): the dirs of the
	// item being typed are offered (mountDirCands).
	dirs bool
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
	if i < 0 || keys[i].values == nil && !keys[i].dirs {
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
	// A list of dirs: the saved list only before the first comma.
	if keys[i].current != nil && !(keys[i].dirs && len(have) > 0) {
		if now = keys[i].current(); now != "" {
			cs = append(cs, cand{pre + now, "current"})
		}
	}
	if keys[i].dirs {
		item := strings.TrimPrefix(k+"="+v, pre)
		for _, d := range mountDirCands(item, homeDir()) {
			cs = append(cs, cand{pre + d, ""})
		}
		return cs
	}
	for _, val := range keys[i].values() {
		if val != now && !slices.Contains(have, val) && !(len(have) > 0 && val == "none") {
			cs = append(cs, cand{pre + val, ""})
		}
	}
	return cs
}

// setupComplete completes the last of words: -m's machine or KEY=VALUE.
func setupComplete(ctx context.Context, w io.Writer, words []string) {
	words, arg, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	if ts, ok := templateComplete(words); ok {
		cs = ts
		return
	}
	if strings.HasPrefix(cur, "-") {
		fl, _ := setupFlags()
		fl.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" && f.Name != "machine" {
				cs = append(cs, cand{"--" + f.Name, compOneLine(f.Usage)})
			}
		})
		cs = append(cs, machineOptCand, cand{"--help", "show help"})
		return
	}
	cs = kvCands(cur, prev, setupKV(func() *settings.Settings { return savedSettings(ctx, arg) }))
}

// setupKV are setup's keys for completion; saved gives the settings whose
// values are offered first (nil: none).
func setupKV(saved func() *settings.Settings) []kvKey {
	var h *settings.Host
	host := func() settings.Host {
		if h == nil {
			d := settings.DetectHost()
			h = &d
		}
		return *h
	}
	var keys []kvKey
	for _, k := range settings.SetupKeys() {
		keys = append(keys, kvKey{name: k, desc: settings.KeyHelp(k), list: k == "features" || k == "mounts", dirs: k == "mounts",
			values:  func() []string { return settings.KeyValues(host(), k) },
			current: func() string { return settings.CurrentValue(saved(), k) }})
	}
	return keys
}

// startComplete completes the last of words after vmchamp start (scratch:
// after vmchamp scratch): -m's machine, an option, or KEY=VALUE, which only
// a machine without settings takes.
func startComplete(scratch bool) func(ctx context.Context, w io.Writer, words []string) {
	name := "start"
	if scratch {
		name = "scratch"
	}
	return func(ctx context.Context, w io.Writer, words []string) {
		cur := words[len(words)-1]
		if slices.Contains(words[:len(words)-1], "--") {
			return // the command of the machine: vmchamp knows none of its words
		}
		if len(words) > 1 && isMachineOpt(words[len(words)-2]) || machineValueWord(cur) != cur {
			machinesComplete(ctx, w, words, scratch)
			return
		}
		words, given := machineWords(words)
		prev := words[:len(words)-1]
		var cs []cand
		defer func() { writeCands(w, cs, cur) }()
		if ts, ok := templateComplete(words); ok {
			cs = ts
			return
		}
		if strings.HasPrefix(cur, "-") {
			startFlags(name).VisitAll(func(f *flag.Flag) {
				if f.Usage != "" { // not a short name (-d, -y, -m)
					cs = append(cs, cand{"--" + f.Name, compOneLine(strings.Join(strings.Fields(f.Usage), " "))})
				}
			})
			cs = append(cs, cand{"--help", "show help"})
			return
		}
		// Only a new machine takes KEY=VALUE: scratch without -m makes one.
		switch {
		case scratch && len(given) > 0:
			if s, _ := settingsOf(project.Scratch(given[len(given)-1])); s != nil {
				return
			}
		case !scratch:
			if savedSettings(ctx, lastOr(given, "")) != nil {
				return
			}
		}
		cs = kvCands(cur, prev, setupKV(func() *settings.Settings { return nil }))
	}
}

// lastOr is the last of s, else or.
func lastOr(s []string, or string) string {
	if len(s) == 0 {
		return or
	}
	return s[len(s)-1]
}

// savedSettings returns the project's saved settings, or nil.
func savedSettings(ctx context.Context, arg string) *settings.Settings {
	p, err := findTarget(ctx, arg)
	if err != nil {
		return nil
	}
	s, _ := settingsOf(p)
	return s
}

// settingsOf loads p's saved settings (nil, nil if none).
func settingsOf(p *project.Project) (*settings.Settings, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	return settings.Load(path)
}

func configKV() []kvKey {
	var ks []kvKey
	for _, k := range config.Keys {
		ks = append(ks, kvKey{name: k.Name, desc: k.Description, values: func() []string { return k.Values },
			list: k.Kind == tomlkv.List, dirs: k.Name == "mounts", current: func() string { return currentConfig(k.Name) }})
	}
	return ks
}

// commandFlags returns the flag set the command itself builds.
func commandFlags(name string) *flag.FlagSet {
	fl := ownFlags(name)
	if machineCommands[name] && fl.Lookup("machine") == nil {
		machineFlag(fl) // as load adds it
	}
	return fl
}

// machineCommands are the commands that take a machine with -m.
var machineCommands = map[string]bool{
	"start": true, "scratch": true, "stop": true, "pull": true, "rm": true, "move": true,
	"status": true, "logs": true, "setup": true, "features": true,
	"filter": true, "fork": true, "mounts": true, "auth": true,
}

func ownFlags(name string) *flag.FlagSet {
	switch name {
	case "start", "scratch":
		return startFlags(name)
	case "setup":
		fl, _ := setupFlags()
		return fl
	case "status":
		fl, _, _ := statusFlags()
		return fl
	case "rm":
		fl, _, _, _, _, _ := rmFlags()
		return fl
	case "ls":
		fl, _ := lsFlags()
		return fl
	case "logs":
		fl, _ := logsFlags()
		return fl
	case "filter":
		fl, _ := filterFlags()
		return fl
	case "features":
		fl, _ := featuresFlags()
		return fl
	case "mounts":
		fl, _ := mountsFlags()
		return fl
	case "auth":
		fl, _, _ := authFlags()
		return fl
	case "skill":
		fl, _ := skillFlags()
		return fl
	case "help":
		fl, _ := helpFlags()
		return fl
	case "move":
		fl, _, _, _ := moveFlags()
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
	shells := orList(slices.Sorted(maps.Keys(compShells)))
	switch {
	case *install && *uninstall:
		commandError(fl.Name(), "--install or --uninstall, not both")
	case *path != "" && (*install || *uninstall):
		commandError(fl.Name(), "--path only when printing a script, not with --install or --uninstall")
	case *path != "" && !filepath.IsAbs(*path):
		commandError(fl.Name(), "--path %q is not absolute (e.g. /usr/bin/vmchamp)", *path)
	case len(args) == 0 && !*install && !*uninstall:
		commandError(fl.Name(), "name a shell: %s", shells)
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
		commandError(fl.Name(), "unknown shell %q: %s", shell, shells)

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
