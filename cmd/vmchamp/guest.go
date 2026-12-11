package main

// vmchamp internal guest …, vmchamp internal reclaimd: the tools of a vm machine (package
// guest), run as root by its units from the guest binary (plan.GuestBin);
// guest info is vmchamp-info's, in any machine, as anyone. Hidden: not
// in docs. Those of a vm refuse to run anywhere else (guest.CheckVM):
// on a host, as root, they would set its clock or hostname, or shrink
// its page cache every 10 s.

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

// guestCmds are the subcommands of vmchamp internal guest, by name: how many
// arguments each takes (-1: its own flags), and the tool.
// vm: the tool runs only in a vmchamp vm (checkVM).
var guestCmds = map[string]struct {
	args int
	vm   bool
	run  func(args []string) error
}{
	// vmchamp-hostname's, at each boot of a vm.
	"hostname": {0, true, func([]string) error { return guest.Hostname(os.Stdout) }},
	// The bridge's (guestClock, vm only), over ssh: settime <unix-nanos>.
	"settime": {1, true, func(a []string) error { return guest.SetTime(os.Stdout, a[0]) }},
	// vmchamp-info's (plan.InfoCommand), as whoever runs it, in a vm
	// or a container; outside a machine it says so itself.
	"info": {-1, false, runGuestInfo},
	// The feature layer build's (plan.LayerScript), as root, in a vm or
	// a container: a layer VM or a build container, before any Setup
	// (no InfoFile), so no check of its own.
	"install": {-1, false, runGuestInstall},
	// The desktop's (plan.DesktopSession), as its user: the wallpaper,
	// kept fitted to the screen until the X server ends.
	"wallpaper": {1, false, func(a []string) error {
		// Until SIGTERM (kill, the session's stop) too, not only the X
		// server's end: the command's own context does not reach here.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
		defer stop()
		return guest.Wallpaper(ctx, a[0])
	}},
}

// checkVM is CheckVM for the in-machine command cmd: nil in a vmchamp
// vm, else the error to exit 1 with, before cmd does anything.
func checkVM(cmd string) error {
	if err := guest.CheckVM(); err != nil {
		return fmt.Errorf("%s runs only in a vmchamp vm, where its unit or the bridge starts it; refused: %w", cmd, err)
	}
	return nil
}

// runGuest is `vmchamp internal guest <tool> [args]`.
func runGuest(_ context.Context, args []string) error {
	// A tool with flags of its own gets them all, --help included.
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
		commandError(fl.Name(), "want a tool: hostname, settime, info, install, wallpaper")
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

// runGuestInfo is `vmchamp internal guest info [-v] [--json]`: what vmchamp-info
// prints. Outside a vmchamp machine it says so and exits 1. `vmchamp
// guest info filter ...` is vmchamp-info filter (guest.InfoFilter).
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

// runGuestInstall is `vmchamp internal guest install [--dry-run] [--user=u]
// name…`: the feature layer build's install. Exit 1 on an error, 2 for
// a wrong use.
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

// runReclaimd is `vmchamp internal reclaimd`, until SIGTERM (systemd stops it).
func runReclaimd(ctx context.Context, args []string) error {
	fl := newFlags("internal reclaimd")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "want no arguments")
	}
	if err := checkVM("reclaimd"); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer cancel()
	return guest.DefaultReclaimd.Run(ctx, os.Stdout)
}

// inGuest are the commands that run in a machine, not on the host.
var inGuest = map[string]bool{"container-boot": true, "container-limits": true, "guest": true, "reclaimd": true}

// guestTheme sets ui's theme in a machine (inGuest) as the prompt has
// it (guest.Theme): never auto, so nothing there asks the terminal.
func guestTheme() { ui.SetTheme(guest.Theme()) }
