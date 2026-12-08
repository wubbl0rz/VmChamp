package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// skillFlags is vmchamp skill's flag set; machine: --machine.
func skillFlags() (fl *flag.FlagSet, machine *bool) {
	fl = newFlags("skill")
	machine = fl.Bool("machine", false, "print vmchamp-machine, the skill for agents in a machine")
	return fl, machine
}

// runSkill is vmchamp skill [--machine]: prints the host skill, or the
// machine's, from the binary.
func runSkill(_ context.Context, args []string) error {
	fl, machine := skillFlags()
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "want no arguments")
	}
	s := skill.Host
	if *machine {
		s = skill.Machine
	}
	_, err := fmt.Fprint(os.Stdout, s)
	return err
}
