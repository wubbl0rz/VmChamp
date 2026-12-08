package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// doc is a command in the overview: its name and its line there. Its
// pages are in pages (helppages.go) and helptext/.
type doc struct {
	name    string
	summary string // one line, for the overview
}

// docs lists the commands in the order the overview shows them.
var docs = []doc{
	{"start", "start the machine (building it if needed) and connect"},
	{"scratch", "start a scratch machine (making it if needed) and connect"},
	{"stop", "stop the machine, it keeps everything"},
	{"pull", "fetch the branches of a cloned machine's /work into the project"},
	{"rm", "remove the machine, its settings, rules, home and ssh config"},
	{"move", "move the project's directory, and what vmchamp keeps of it"},
	{"ls", "list all machines, with their project directory"},
	{"status", "show the machine, its settings and what is wrong with it"},
	{"self", "vmchamp itself: check the host, its settings, upgrade"},
	{"logs", "show the logs vmchamp keeps of the machine on the host"},
	{"setup", "ask the settings again"},
	{"features", "list the features; make, edit, remove and test your own"},
	{"network", "show or change the network mode, also only for a while"},
	{"filter", "list or change the network rules of network mode filtered"},
	{"skill", "print the skill that teaches AI agents to use vmchamp"},
	{"completion", "print or install the shell completion (bash, zsh or fish)"},
}

// helpDoc is help itself: its pages (vmchamp help --help, vmchamp help
// help) say how the help works. Not in the overview, whose More line
// says it.
var helpDoc = doc{"help", "how the help works: short pages, full pages, the overview"}

// hiddenDocs are the commands with pages of their own (vmchamp help
// unattended) that are not in the overview nor in the shell
// completion: unattended is for programs, apparmor-profile is named
// by start and status when it is needed.
var hiddenDocs = []doc{
	{"unattended", "the commands for programs (agents, scripts, CI)"},
	{"apparmor-profile", "the AppArmor profile for vmchamp's virtiofsd"},
	{"fork", "copy the project to another host over ssh (a preview)"},
}

// findDoc is the doc of command name, hidden ones too.
func findDoc(name string) (doc, bool) {
	all := allDocs()
	i := slices.IndexFunc(all, func(d doc) bool { return d.name == name })
	if i < 0 {
		return doc{}, false
	}
	return all[i], true
}

// allDocs are the commands with pages: the overview's, help, the
// hidden ones.
func allDocs() []doc {
	return slices.Concat(docs, []doc{helpDoc}, hiddenDocs)
}

// isHelp tells a request for help: -h, --help, -help.
func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "-help"
}

// tagline is what vmchamp is, as the README says it.
const tagline = "Simple and fast sandboxed VMs and containers for your projects, quick tests and AI agents."

// overview prints the help of vmchamp itself.
func overview(w io.Writer) {
	ui.Logo(w)
	for i, l := range wrapWords("VmChamp "+version.String()+" · "+tagline, 70) {
		if i == 0 {
			l = ui.Bold("VmChamp") + strings.TrimPrefix(l, "VmChamp")
		}
		fmt.Fprintln(w, l)
	}
	fmt.Fprintf(w, "\n%s vmchamp <command> [options] [name | dir]\n", ui.Bold("Usage:"))
	width := len("VMCHAMP_DIR")
	for _, d := range docs {
		width = max(width, len(d.name))
	}
	column := func(title string, rows [][2]string) {
		fmt.Fprintf(w, "\n%s\n", ui.Bold(title))
		for _, r := range rows {
			fmt.Fprintf(w, "  %s  %s\n", ui.Cyan(pad(r[0], width)), r[1])
		}
	}
	var cmds [][2]string
	for _, d := range docs {
		cmds = append(cmds, [2]string{d.name, d.summary})
	}
	column("Commands:", cmds)
	column("Options:", [][2]string{{"-h, --help", "this page"}, {"--version", "print vmchamp's version"}})
	fmt.Fprint(w, `
[name | dir] is a project: by its machine's name or by its directory.
Without it, the project of the current directory.

vmchamp unattended <command> is for scripts and agents: it asks
nothing and prints JSON (vmchamp help unattended).
`)
	column("Environment:", [][2]string{{"VMCHAMP_DIR", "keep vmchamp's files in another directory (vmchamp help self)"}})
	fmt.Fprintf(w, "\n%s vmchamp <command> --help is a command's short page,\n", ui.Bold("More:"))
	fmt.Fprintf(w, "vmchamp help <command> its full page.\n")
}

// wrapWords breaks s into lines of at most n runes, at spaces.
func wrapWords(s string, n int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > n {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// newFlags returns the flag set of command name, whose usage is the
// command's help page.
// shortFlags are the short names of options, "command short": long.
var shortFlags = map[string]string{"rm y": "yes", "move y": "yes", "fork y": "yes"}

func newFlags(name string) *flag.FlagSet {
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	// Errors are reported by load, help is asked for before parsing.
	fl.SetOutput(io.Discard)
	fl.Usage = func() { commandHelp(fl.Output(), name, fl) }
	return fl
}

// helpFull is set by vmchamp help <command>: the help a command
// prints is then its full page, not its short one.
var helpFull bool

// helpAt is set by vmchamp help <command> <subcommand ...>: the full
// page opens at the subcommand's section.
var helpAt string

// commandHelp prints the page of command name: the short one, or with
// helpFull the full one. fl is the command's flag set, if it has one:
// a page without options of its own lists those of fl.
func commandHelp(w io.Writer, name string, fl *flag.FlagSet) {
	p, ok := pages[name]
	if !ok {
		// vmchamp's own commands (internal): only the usage and options.
		fmt.Fprintf(w, "%s vmchamp %s [options]\n", ui.Bold("Usage:"), name)
		writeOptions(w, flagOpts(name, fl))
		return
	}
	if p.opts == nil && fl != nil && fl.Name() == name {
		p.opts = flagOpts(name, fl)
	}
	if !helpFull {
		writePage(w, name, p)
		return
	}
	text, line := fullPage(name, p, helpAt)
	showPaged(w, text, line)
}

// flagOpts are the options of fl as a page lists them: --name, with
// its short name if it has one (-y, --yes), and VALUE for one that
// takes a value.
func flagOpts(name string, fl *flag.FlagSet) [][2]string {
	var opts [][2]string
	if fl == nil {
		return nil
	}
	fl.VisitAll(func(f *flag.Flag) {
		if f.Usage == "" && fl.Lookup(shortFlags[name+" "+f.Name]) != nil {
			return // shown by its long name
		}
		n := "--" + f.Name
		for short, long := range shortFlags {
			if long == f.Name && strings.HasPrefix(short, name+" ") {
				n = "-" + strings.TrimPrefix(short, name+" ") + ", " + n
			}
		}
		value, usage := flag.UnquoteUsage(f)
		if !isBool(f) {
			if value == "string" {
				value = "value"
			}
			n += " " + strings.ToUpper(value)
		}
		opts = append(opts, [2]string{n, usage})
	})
	return opts
}

// showPaged writes text to w: through $PAGER (else less) if w is a
// terminal, as git help does. line > 1 is the line, counted from 1,
// to show first: less opens there (+Ng) and one can scroll back; any
// other way it shows the text from that line on.
func showPaged(w io.Writer, text string, line int) {
	from := func() string {
		if line <= 1 {
			return text
		}
		lines := strings.SplitAfter(text, "\n")
		return strings.Join(lines[min(line-1, len(lines)):], "")
	}
	if w != io.Writer(os.Stdout) || !stdoutTerminal() {
		io.WriteString(w, from())
		return
	}
	pg, less := pagerCommand()
	if pg == "" {
		io.WriteString(w, from())
		return
	}
	if line > 1 {
		if less {
			pg += fmt.Sprintf(" +%dg", line)
		} else {
			text = from()
		}
	}
	pw, done, err := startPager(context.Background(), pg)
	if err != nil {
		io.WriteString(w, text)
		return
	}
	io.WriteString(pw, text)
	done()
}

func isBool(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

func pad(s string, n int) string { return s + strings.Repeat(" ", n-len(s)) }

// flagError words an error of flag.Parse with the options as --name, as the
// help shows them: "flag provided but not defined: -x" is "unknown option --x".
func flagError(err error) string {
	msg := err.Error()
	if n, ok := strings.CutPrefix(msg, "flag provided but not defined: "); ok {
		return "unknown option --" + strings.TrimLeft(n, "-")
	}
	if n, ok := strings.CutPrefix(msg, "flag needs an argument: "); ok {
		return "option --" + strings.TrimLeft(n, "-") + " needs a value"
	}
	return strings.NewReplacer("flag -", "option --", " for -", " for --").Replace(msg)
}

// usageError reports a wrong command line, with a pointer to the help, and
// exits 2.
func usageError(f string, a ...any) {
	ui.Problem(os.Stderr, ui.KindError, fmt.Sprintf(f, a...), "vmchamp --help")
	os.Exit(2)
}

// commandError is usageError for a wrong command line of command name,
// pointing at its help page.
func commandError(name, f string, a ...any) {
	ui.Problem(os.Stderr, ui.KindError, fmt.Sprintf(f, a...), "vmchamp "+name+" --help")
	os.Exit(2)
}

// configKeysHelp lists config.Keys for the config page: each key with
// its description, default and what a change of it means.
func configKeysHelp() string {
	width := 0
	for _, k := range config.Keys {
		width = max(width, len(k.Name))
	}
	var b strings.Builder
	for _, k := range config.Keys {
		text := strings.ToUpper(k.Description[:1]) + k.Description[1:] + ". Default: " + k.Default + "."
		if k.Consequence != "" {
			text += " " + k.Consequence
		}
		line := "  " + pad(k.Name, width) + " "
		for _, w := range strings.Fields(text) {
			if len(line)+1+len(w) > 72 {
				b.WriteString(line + "\n")
				line = strings.Repeat(" ", width+4) + w
				continue
			}
			line += " " + w
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// repoHostsHelp lists the fixed mirror hosts of each Linux
// (plan.Distro.RepoHostsFor) on every architecture for the setup page,
// one line per Linux, indented. A host of
// only some of the Linux's architectures names them.
func repoHostsHelp() string {
	type group struct {
		label string
		hosts []string
	}
	var groups []*group
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		label := strings.Fields(d.Title)[0]
		i := slices.IndexFunc(groups, func(g *group) bool { return g.label == label })
		if i < 0 {
			groups = append(groups, &group{label: label})
			i = len(groups) - 1
		}
		g := groups[i]
		arches := plan.Arches
		if d.Arches != nil {
			arches = d.Arches
		}
		var hosts []string
		on := map[string][]string{} // host: its architectures
		for _, a := range arches {
			for _, h := range d.RepoHostsFor(a) {
				if !slices.Contains(hosts, h) {
					hosts = append(hosts, h)
				}
				on[h] = append(on[h], a)
			}
		}
		for _, h := range hosts {
			if len(on[h]) < len(arches) {
				h += " (" + strings.Join(on[h], ", ") + ")"
			}
			if !slices.Contains(g.hosts, h) {
				g.hosts = append(g.hosts, h)
			}
		}
	}
	width := 0
	for _, g := range groups {
		width = max(width, len(g.label))
	}
	var b strings.Builder
	for _, g := range groups {
		line := "    " + pad(g.label, width) + "  "
		indent := strings.Repeat(" ", len(line))
		for i, h := range g.hosts {
			w := h
			if i < len(g.hosts)-1 {
				w += ","
			}
			if i > 0 && len(line)+1+len(w) > 72 {
				b.WriteString(line + "\n")
				line = indent + w
				continue
			}
			if i > 0 {
				line += " "
			}
			line += w
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}
