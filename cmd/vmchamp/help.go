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

	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// doc is a command in the overview; its page is in pages (helppages.go).
type doc struct {
	name    string
	summary string // one line, for the overview
}

var docs = []doc{
	{"start", "start the machine, building it if needed, and connect"},
	{"scratch", "start a scratch machine without a project and connect"},
	{"stop", "stop the machine; its disk stays"},
	{"pull", "fetch the branches of a cloned machine into the project"},
	{"rm", "remove the machine and what vmchamp keeps of the project"},
	{"move", "move a project directory and its data (experimental)"},
	{"export", "write the project with its home into a file (experimental)"},
	{"import", "set up the project of an export file here (experimental)"},
	{"ls", "list all machines"},
	{"status", "show the machine, its settings and its problems"},
	{"self", "check the host, change settings, upgrade vmchamp"},
	{"logs", "show the machine logs on the host"},
	{"setup", "ask the project settings again"},
	{"features", "list features; make, edit, remove and test your own"},
	{"filter", "show or change the network rules of mode filtered"},
	{"mounts", "share host dirs with the machine, machine dirs with the host"},
	{"auth", "log in once, reuse it in your machines: Claude Code, Codex, ssh"},
	{"skill", "print the skill that teaches AI agents to use vmchamp"},
	{"completion", "install or print shell completion (bash, zsh or fish)"},
	{"help", "this overview; --guide: the whole guide in a pager"},
}

// hiddenDocs are commands with pages that are in neither the overview nor
// shell completion.
var hiddenDocs = []doc{
	{"unattended", "print JSON for programs (agents, scripts, CI)"},
	{"fork", "copy the project to another host over ssh (experimental)"},
}

func findDoc(name string) (doc, bool) {
	all := allDocs()
	i := slices.IndexFunc(all, func(d doc) bool { return d.name == name })
	if i < 0 {
		return doc{}, false
	}
	return all[i], true
}

func allDocs() []doc {
	return slices.Concat(docs, hiddenDocs)
}

func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "-help"
}

// tagline matches the README.
const tagline = "Simple and fast sandboxed VMs and containers for your projects, quick tests or AI agents."

// guideURL is the guide folder of the repo on GitHub.
const guideURL = "https://github.com/wubbl0rz/VmChamp/tree/master/guide"

func overview(w io.Writer) {
	ui.Logo(w)
	for i, l := range wrapWords("VmChamp "+version.String()+" · "+tagline, 70) {
		if i == 0 {
			l = ui.Bold("VmChamp") + strings.TrimPrefix(l, "VmChamp")
		}
		fmt.Fprintln(w, l)
	}
	fmt.Fprintf(w, "\n%s vmchamp COMMAND [options]\n", ui.Bold("Usage:"))
	width := 0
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
	column("Options:", [][2]string{{"-h, --help", "show this help"}, {"--version", "print the vmchamp version"}})
	fmt.Fprint(w, `
vmchamp unattended COMMAND prints JSON for scripts and agents and
never asks.
`)
	fmt.Fprintf(w, "\nRun vmchamp COMMAND --help for details, vmchamp help --guide for the\nwhole guide. %s %s\n", ui.Bold("Online:"), guideURL)
}

func helpFlags() (fl *flag.FlagSet, guide *bool) {
	fl = newFlags("help")
	guide = fl.Bool("guide", false, "the whole guide in a pager, with contents")
	return fl, guide
}

// helpCmd prints the overview or, with --guide, the whole guide. A
// command's help is its --help only.
func helpCmd(_ context.Context, args []string) error {
	fl, guide := helpFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "help takes only --guide, not %s", strings.Join(fl.Args(), " "))
	}
	if *guide {
		return showGuide(os.Stdout)
	}
	overview(os.Stdout)
	return nil
}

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

// shortFlags are the short option names, "command short": long.
var shortFlags = map[string]string{
	"rm y": "yes", "move y": "yes", "fork y": "yes", "import y": "yes", "export o": "output", "self repair y": "yes", "self uninstall y": "yes",
	"start y": "yes", "start d": "detach", "scratch y": "yes", "scratch d": "detach",
	"start t": "tty", "scratch t": "tty",
}

// newFlags returns command name's flag set; its usage is the help page.
func newFlags(name string) *flag.FlagSet {
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	// Errors are reported by the caller; help is handled before parsing.
	fl.SetOutput(io.Discard)
	fl.Usage = func() { commandHelp(fl.Output(), name, fl) }
	return fl
}

// commandHelp prints command name's page; a page without its own options
// lists those of fl.
func commandHelp(w io.Writer, name string, fl *flag.FlagSet) {
	p, ok := pages[name]
	if !ok {
		// Internal commands: only the usage and options.
		fmt.Fprintf(w, "%s vmchamp %s [options]\n", ui.Bold("Usage:"), name)
		writeOptions(w, flagOpts(name, fl))
		return
	}
	if p.opts == nil && fl != nil && fl.Name() == name {
		p.opts = flagOpts(name, fl)
	}
	writePage(w, p)
}

// flagOpts are fl's options as a page lists them: "-y, --yes", and VALUE
// for those taking a value.
func flagOpts(name string, fl *flag.FlagSet) [][2]string {
	var opts [][2]string
	if fl == nil {
		return nil
	}
	fl.VisitAll(func(f *flag.Flag) {
		if f.Usage == "" && (fl.Lookup(shortFlags[name+" "+f.Name]) != nil || f.Name == "m" && fl.Lookup("machine") != nil) {
			return // shown by its long name
		}
		n := "--" + f.Name
		for short, long := range shortFlags {
			if long == f.Name && strings.HasPrefix(short, name+" ") {
				n = "-" + strings.TrimPrefix(short, name+" ") + ", " + n
			}
		}
		if f.Name == "machine" && fl.Lookup("m") != nil {
			n = "-m, " + n // every command's -m
		}
		value, usage := flag.UnquoteUsage(f)
		if !isBool(f) {
			switch {
			case f.Name == "machine" && fl.Lookup("m") != nil:
				value = "NAME|DIR"
			case value == "string":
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

// flagError rewords flag.Parse errors with --name, as the help writes
// options: "flag provided but not defined: -x" becomes "unknown option --x".
func flagError(err error) string {
	msg := err.Error()
	if _, rest, ok := strings.Cut(msg, ": "+machineTwice); ok {
		return machineTwice + rest
	}
	if n, ok := strings.CutPrefix(msg, "flag provided but not defined: "); ok {
		return "unknown option --" + strings.TrimLeft(n, "-")
	}
	if n, ok := strings.CutPrefix(msg, "flag needs an argument: "); ok {
		return "option --" + strings.TrimLeft(n, "-") + " needs a value"
	}
	return strings.NewReplacer("flag -", "option --", " for -", " for --").Replace(msg)
}

// usageError reports a wrong command line, points to the help, and exits 2.
func usageError(f string, a ...any) {
	ui.Problem(os.Stderr, ui.KindError, fmt.Sprintf(f, a...), "vmchamp --help")
	os.Exit(failCode(2))
}

// commandError is usageError pointing at command name's help page.
func commandError(name, f string, a ...any) {
	ui.Problem(os.Stderr, ui.KindError, fmt.Sprintf(f, a...), "vmchamp "+name+" --help")
	os.Exit(failCode(2))
}
