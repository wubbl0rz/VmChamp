package main

// vmchamp internal guest and reclaimd are in-machine tools (package guest),
// run as root by the machine's units; guest info backs vmchamp-info.
// The vm-only tools refuse to run elsewhere (guest.CheckVM): as root on a
// host they would set its clock or hostname, or drop its page cache every
// 10 s.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// guestCmds: args is the argument count (-1: own flags); vm means vmchamp
// vms only (checkVM).
var guestCmds = map[string]struct {
	args int
	vm   bool
	run  func(args []string) error
}{
	// vmchamp-hostname, at each vm boot.
	"hostname": {0, true, func([]string) error { return guest.Hostname(os.Stdout) }},
	// From the bridge over ssh (guestClock): settime <unix-nanos>.
	"settime": {1, true, func(a []string) error { return guest.SetTime(os.Stdout, a[0]) }},
	// vmchamp-info, as any user; outside a machine it says so itself.
	"info": {-1, false, runGuestInfo},
	// The feature layer build (plan.LayerScript) runs before any Setup, so
	// there is no InfoFile for a vm check.
	"install": {-1, false, runGuestInstall},
	// vmchamp start, after Setup: Docker's and Podman's pools.
	"netpools": {-1, false, func(a []string) error { return guest.NetPoolsApply(os.Stdout, a) }},
}

func checkVM(cmd string) error {
	if err := guest.CheckVM(); err != nil {
		return fmt.Errorf("%s runs only in a vmchamp vm, where its unit or the bridge starts it; refused: %w", cmd, err)
	}
	return nil
}

func runGuest(_ context.Context, args []string) error {
	// A tool with its own flags gets all args, --help included.
	if len(args) > 0 {
		if c, ok := guestCmds[args[0]]; ok && c.args < 0 {
			if c.vm {
				if err := checkVM("guest " + args[0]); err != nil {
					return err
				}
			}
			return c.run(args[1:])
		}
	}
	fl := newFlags("internal guest")
	parseFlags(fl, args)
	if fl.NArg() < 1 {
		commandError(fl.Name(), "want a tool: hostname, settime, info, install, netpools")
	}
	c, ok := guestCmds[fl.Arg(0)]
	if !ok {
		commandError(fl.Name(), "unknown tool %q", fl.Arg(0))
	}
	if c.args >= 0 && fl.NArg()-1 != c.args {
		commandError(fl.Name(), "%s wants %d arguments", fl.Arg(0), c.args)
	}
	if c.vm {
		if err := checkVM("guest " + fl.Arg(0)); err != nil {
			return err
		}
	}
	return c.run(fl.Args()[1:])
}

// runGuestInfo exits 1 outside a vmchamp machine. `info filter ...` is
// vmchamp-info filter (guest.InfoFilter).
func runGuestInfo(args []string) error {
	if len(args) > 0 && args[0] == "filter" {
		os.Exit(guest.InfoFilter(os.Stdout, os.Stderr, args[1:]))
	}
	fl := flag.NewFlagSet("vmchamp-info", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	asJSON := fl.Bool("json", false, "")
	verbose := fl.Bool("v", false, "")
	if err := fl.Parse(args); err != nil || fl.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: vmchamp-info [-v] [--json]\n       vmchamp-info filter [test <target> | blocked] (vmchamp-info filter --help)")
		os.Exit(2)
	}
	in, err := guest.GatherInfo()
	if errors.Is(err, guest.ErrNotMachine) {
		fmt.Fprintln(os.Stderr, "vmchamp-info: you are not in a vmchamp machine")
		os.Exit(1)
	}
	if err != nil {
		return err
	}
	guest.AskFilter(in, *asJSON)
	return guest.WriteInfo(os.Stdout, in, *asJSON, *verbose, !*asJSON && ui.Color())
}

// runGuestInstall exits 1 on an error, 2 on wrong usage.
func runGuestInstall(args []string) error {
	err := guest.Install(os.Stdout, args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, guest.ErrHelp):
		fmt.Println(guest.InstallUsage)
		return nil
	case errors.Is(err, guest.ErrUsage):
		fmt.Fprintln(os.Stderr, guest.InstallUsage)
		os.Exit(2)
	default:
		fmt.Fprintln(os.Stderr, "vmchamp internal guest install: "+err.Error())
	}
	os.Exit(1)
	return nil
}

// runReclaimd runs until SIGTERM from systemd.
func runReclaimd(ctx context.Context, args []string) error {
	fl := newFlags("internal reclaimd")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	if err := checkVM("reclaimd"); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer cancel()
	return guest.DefaultReclaimd.Run(ctx, os.Stdout)
}

var inGuest = map[string]bool{"container-boot": true, "container-limits": true, "container-usb": true, "guest": true, "reclaimd": true}

// guestTheme uses the prompt's theme, never auto, so nothing in the machine
// queries the terminal.
func guestTheme() { ui.SetTheme(guest.Theme()) }
