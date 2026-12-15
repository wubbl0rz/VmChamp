package main

// Shared parsing: options among positionals, subcommands (self,
// unattended) and the machine option -m, --machine.

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// parseInterspersed parses fl's options anywhere among args (until --),
// e.g. logs app --follow, and returns the rest (also as fl.Args()).
func parseInterspersed(fl *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		parseFlags(fl, args)
		rest := fl.Args()
		if i := len(args) - len(rest); len(rest) == 0 || i > 0 && args[i-1] == "--" {
			pos = append(pos, rest...)
			fl.Parse(append([]string{"--"}, pos...)) // only sets fl.Args()
			return pos
		}
		pos, args = append(pos, rest[0]), rest[1:]
	}
}

type subcommand struct {
	name    string
	summary string // for the list of the command's page and completion
	run     func(context.Context, []string) error
	flags   func() *flag.FlagSet // its flag set, as run builds it
}

func subcommandNames(cs []subcommand) []string {
	var names []string
	for _, c := range cs {
		names = append(names, c.name)
	}
	return names
}

func findSubcommand(cs []subcommand, name string) *subcommand {
	if i := slices.IndexFunc(cs, func(c subcommand) bool { return c.name == name }); i >= 0 {
		return &cs[i]
	}
	return nil
}

// runSubcommand runs the subcommand args[0] names; an unknown one is cmd's error.
func runSubcommand(ctx context.Context, cmd string, cs []subcommand, args []string) error {
	c := findSubcommand(cs, args[0])
	if c == nil {
		commandError(cmd, "unknown command %q: %s", args[0], orList(subcommandNames(cs)))
	}
	return c.run(ctx, args[1:])
}

// orList is xs as "a, b or c" for a message.
func orList(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " or " + xs[len(xs)-1]
}

// machineFlagUsage is the help text of -m, --machine.
const machineFlagUsage = "the machine, not the one of this directory"

// machineFlag adds -m, --machine NAME|DIR to fl: the machine a command
// works on ("": the current directory's project). Given twice, it is an
// error (machineTwice), not the last one silently.
func machineFlag(fl *flag.FlagSet) *string {
	v := &machineValue{cmd: fl.Name(), val: new(string)}
	fl.Var(v, "machine", machineFlagUsage)
	fl.Var(v, "m", "")
	return v.val
}

// machineTwice starts the error of a second -m to a command that takes
// one machine; flagError takes it out of the flag package's wording.
const machineTwice = "-m given twice: "

// machineValue is the value of a one-machine -m, --machine (both names).
type machineValue struct {
	cmd string // the command, for the error
	val *string
	set bool
}

func (v *machineValue) String() string {
	if v == nil || v.val == nil {
		return ""
	}
	return *v.val
}

func (v *machineValue) Set(s string) error {
	if v.set {
		return fmt.Errorf("%s%s takes one machine", machineTwice, v.cmd)
	}
	v.set, *v.val = true, s
	return nil
}

// machineList is a repeatable -m, --machine.
type machineList []string

func (l *machineList) String() string     { return strings.Join(*l, " ") }
func (l *machineList) Set(s string) error { *l = append(*l, s); return nil }

// machinesFlag adds a repeatable -m, --machine to fl.
func machinesFlag(fl *flag.FlagSet) *machineList {
	l := new(machineList)
	fl.Var(l, "machine", "a machine, not the one of this directory; repeatable")
	fl.Var(l, "m", "")
	return l
}

// machineOpt is " -m WORD", s as a command line's machine.
func machineOpt(s string) string {
	return " -m " + shellWord(s)
}

// projectOpt is " -m DIR" (-m NAME for a scratch machine): p on a command
// line.
func projectOpt(p *project.Project) string {
	return machineOpt(cmp.Or(p.Dir, p.Name))
}

// hereOpt is "" for the project of the current directory, else
// projectOpt: a hint's command works from anywhere.
func hereOpt(p *project.Project) string {
	if otherProject(p) == "" {
		return ""
	}
	return projectOpt(p)
}

// restartCmd stops and starts the machine of opt (hereOpt).
func restartCmd(opt string) string {
	return "vmchamp stop" + opt + " && vmchamp start" + opt
}

// namesMachine reports whether arg is a machine's name or a directory, so
// a positional arg is the machine given the old way, without -m.
func namesMachine(ctx context.Context, arg string) bool {
	if arg == "" || strings.HasPrefix(arg, "-") {
		return false
	}
	if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
		return true
	}
	if !project.ValidName(arg) {
		return false
	}
	_, err := findTarget(ctx, arg)
	return err == nil
}

// restWord is a word a shell takes as it is, also KEY=VALUE and a,b.
var restWord = regexp.MustCompile(`^[A-Za-z0-9_./+:@%=,-]+$`)

// oldMachineArg exits 2 if arg names a machine (namesMachine): the
// command words cmd (options may follow them) want it as -m, as in
// "vmchamp cmd -m arg rest...".
func oldMachineArg(ctx context.Context, cmd, arg string, rest []string) {
	if !namesMachine(ctx, arg) {
		return
	}
	line := "vmchamp " + cmd + machineOpt(arg)
	for _, r := range rest {
		if !restWord.MatchString(r) {
			r = shellWord(r)
		}
		line += " " + r
	}
	w := strings.Fields(cmd)
	commandError(helpName(w[0], w[1:]), "%s: the machine goes with -m: %s", arg, line)
}

// noArgs exits 2 for positionals pos where cmd takes none: the first as
// an old-style machine (oldMachineArg), else unexpected.
func noArgs(ctx context.Context, cmd string, pos []string) {
	if len(pos) == 0 {
		return
	}
	oldMachineArg(ctx, cmd, pos[0], pos[1:])
	commandError(cmd, "unexpected arguments %q", pos)
}
