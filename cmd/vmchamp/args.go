package main

// Shared parsing: options among positionals, and subcommands (self, unattended).

import (
	"context"
	"flag"
	"slices"
	"strings"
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
		commandError(cmd, "unknown command %q, one of %s", args[0], strings.Join(subcommandNames(cs), ", "))
	}
	return c.run(ctx, args[1:])
}
