package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/skill"
)

func skillFlags() (fl *flag.FlagSet, machine *bool) {
	fl = newFlags("skill")
	machine = fl.Bool("machine", false, "print vmchamp-machine, the skill for agents in a machine")
	return fl, machine
}

// runSkill prints the host skill or, with --machine, the machine's.
func runSkill(_ context.Context, args []string) error {
	fl, machine := skillFlags()
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	s := skill.Host
	if *machine {
		s = skill.Machine
	}
	_, err := fmt.Fprint(os.Stdout, s)
	return err
}
