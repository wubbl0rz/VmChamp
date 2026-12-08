package main

// The parsing that several commands share: options among the
// positionals, and the subcommands of a command (self, unattended).

import (
	"context"
	"flag"
	"slices"
	"strings"
)

// parseInterspersed parses fl's options anywhere among args (until --)
// and returns the other arguments, which fl.Args() is then too: filter
// add app --top allow x, features test build --vm, logs app --follow.
func parseInterspersed(fl *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		parseFlags(fl, args)
		rest := fl.Args()
		// fl stops at a positional, or right after a "--" (all positional).
		if i := len(args) - len(rest); len(rest) == 0 || i > 0 && args[i-1] == "--" {
			pos = append(pos, rest...)
			fl.Parse(append([]string{"--"}, pos...)) // only sets fl.Args()
			return pos
		}
		pos, args = append(pos, rest[0]), rest[1:]
	}
}

// subcommand is a command of a command: self status, unattended ls.
type subcommand struct {
	name    string
	summary string // for the list of the command's page and completion
	run     func(context.Context, []string) error
	flags   func() *flag.FlagSet // its flag set, as run builds it
}

// subcommandNames are the names of cs, in their order.
func subcommandNames(cs []subcommand) []string {
	var names []string
	for _, c := range cs {
		names = append(names, c.name)
	}
	return names
}

// findSubcommand is the one of cs named name, or nil.
func findSubcommand(cs []subcommand, name string) *subcommand {
	if i := slices.IndexFunc(cs, func(c subcommand) bool { return c.name == name }); i >= 0 {
		return &cs[i]
	}
	return nil
}

// runSubcommand runs the one of cs that args[0] names with the
// arguments after it; another name is an error of command cmd.
func runSubcommand(ctx context.Context, cmd string, cs []subcommand, args []string) error {
	c := findSubcommand(cs, args[0])
	if c == nil {
		commandError(cmd, "unknown command %q, one of %s", args[0], strings.Join(subcommandNames(cs), ", "))
	}
	return c.run(ctx, args[1:])
}
