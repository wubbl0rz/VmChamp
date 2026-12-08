package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// doc is a command in the overview: its name and its line there. Its
// page is in pages (helppages.go).
type doc struct {
	name    string
	summary string // one line, for the overview
}

// docs lists the commands in the order the overview shows them.
var docs = []doc{
	{"start", "start the machine, building it if needed, and connect"},
	{"scratch", "start a scratch machine without a project and connect"},
	{"stop", "stop the machine; its disk stays"},
	{"pull", "fetch a cloned machine's branches into the project"},
	{"rm", "remove the machine and what vmchamp keeps of the project"},
	{"move", "move a project directory and its data (experimental)"},
	{"ls", "list all machines"},
	{"status", "show the machine, its settings and its problems"},
	{"self", "check the host, change settings, upgrade vmchamp"},
	{"logs", "show the machine's logs on the host"},
	{"setup", "ask the project settings again"},
	{"features", "list features; make, edit, remove and test your own"},
	{"network", "show or change the network mode"},
	{"filter", "show or change the network rules of mode filtered"},
	{"skill", "print the skill that teaches AI agents to use vmchamp"},
	{"completion", "install or print shell completion (bash, zsh or fish)"},
}

// hiddenDocs are the commands with pages of their own that are not in
// the overview nor in the shell completion: unattended is for programs.
var hiddenDocs = []doc{
	{"unattended", "print JSON for programs (agents, scripts, CI)"},
	{"fork", "copy the project to another host over ssh (experimental)"},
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

// allDocs are the commands with pages: the overview's, then the hidden
// ones.
func allDocs() []doc {
	return slices.Concat(docs, hiddenDocs)
}

// isHelp tells a request for help: -h, --help, -help.
func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "-help"
}

// tagline is what vmchamp is, as the README says it.
const tagline = "Simple and fast sandboxed VMs and containers for your projects, quick tests and AI agents."

// guideURL is where the reference docs are: the guide folder of the
// repo on GitHub.
const guideURL = "https://github.com/wubbl0rz/VmChamp/tree/master/guide"

// overview prints the help of vmchamp itself.
func overview(w io.Writer) {
	ui.Logo(w)
	for i, l := range wrapWords("VmChamp "+version.String()+" · "+tagline, 70) {
		if i == 0 {
			l = ui.Bold("VmChamp") + strings.TrimPrefix(l, "VmChamp")
		}
		fmt.Fprintln(w, l)
	}
	fmt.Fprintf(w, "\n%s vmchamp COMMAND [options] [NAME | DIR]\n", ui.Bold("Usage:"))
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
	column("Options:", [][2]string{{"-h, --help", "show this help"}, {"--version", "print vmchamp's version"}})
	fmt.Fprint(w, `
[NAME | DIR] is a project: its machine's name or its directory.
Without it, the project of the current directory.

vmchamp unattended COMMAND prints JSON for scripts and agents and
never asks.
`)
	column("Environment:", [][2]string{{"VMCHAMP_DIR", "keep vmchamp's files in this directory"}})
	fmt.Fprintf(w, "\nRun vmchamp COMMAND --help for details.\n")
	fmt.Fprintf(w, "%s %s\n", ui.Bold("Docs:"), guideURL)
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
var shortFlags = map[string]string{
	"rm y": "yes", "move y": "yes", "fork y": "yes", "self repair y": "yes", "self uninstall y": "yes",
	"start y": "yes", "start d": "detach", "scratch y": "yes", "scratch d": "detach", "filter y": "yes",
}

func newFlags(name string) *flag.FlagSet {
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	// Errors are reported by load, help is asked for before parsing.
	fl.SetOutput(io.Discard)
	fl.Usage = func() { commandHelp(fl.Output(), name, fl) }
	return fl
}

// commandHelp prints the page of command name. fl is the command's
// flag set, if it has one: a page without options of its own lists
// those of fl.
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
	writePage(w, p)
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
