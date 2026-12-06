package main

// vmchamp apparmor-profile: prints the AppArmor profile for vmchamp's
// virtiofsd (engine.AppArmorProfile). Hidden: a help page of its own,
// not in the overview nor the completion; start and status print the
// line that runs it.

import (
	"context"
	"fmt"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

func runAppArmorProfile(_ context.Context, args []string) error {
	fl := newFlags("apparmor-profile")
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	s, err := engine.AppArmorProfile()
	if err != nil {
		return err
	}
	fmt.Print(s)
	return nil
}
