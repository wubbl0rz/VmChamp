package main

// vmchamp internal guest and reclaimd are in-machine tools (package guest),
// run as root by the machine's units; guest info backs vmchamp-info.
// The vm-only tools refuse to run elsewhere (guest.CheckVM): as root on a
// host they would set its clock, or drop its page cache every 10 s.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// usbipGuestWait is how long guest usbip waits for the host's connection.
const usbipGuestWait = 20 * time.Second

// guestCmds: args is the argument count (-1: own flags); vm means vmchamp
// vms only (checkVM).
var guestCmds = map[string]struct {
	args int
	vm   bool
	run  func(args []string) error
}{
	// From the bridge over ssh (guestClock): settime <unix-nanos>.
	"settime": {1, true, func(a []string) error { return guest.SetTime(os.Stdout, a[0]) }},
	// From the bridge over ssh, as root (vm on a Mac): one USB device over
	// vsock into vhci-hcd (engine.krunSyncUSB).
	"usbip": {0, true, func([]string) error { return usbip.GuestAccept(os.Stdout, usbipGuestWait) }},
	// vmchamp-info, as any user; outside a machine it says so itself.
	"info": {-1, false, runGuestInfo},
	// The feature layer build (plan.LayerScript) runs before any Setup, so
	// there is no InfoFile for a vm check.
	"install": {-1, false, runGuestInstall},
	// vmchamp start, after Setup: Docker's and Podman's pools.
	"netpools": {-1, false, func(a []string) error { return guest.NetPoolsApply(os.Stdout, a) }},
	// vmchamp-desktop (feature desktop), as the machine's user.
	"desktop": {-1, false, runGuestDesktop},
	// vmchamp-plasma (feature desktop-gpu), as the machine user; its session
	// as the user from the unit vmchamp-plasma@USER.
	"plasma": {-1, false, runGuestPlasma},
	// From the bridge, as the machine's user: vmchamp auth claude (authtoken.go).
	"claudeauth": {1, false, runGuestClaudeAuth},
	// The same for vmchamp auth codex (codextoken.go).
	"codexauth": {1, false, runGuestCodexAuth},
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
		commandError(fl.Name(), "want a tool: settime, info, install, netpools, desktop, plasma, claudeauth, codexauth")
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

const guestInfoUsage = "usage: vmchamp-info [-v] [--json]\n       vmchamp-info filter [test <target> | blocked | ask <rule>] (vmchamp-info filter --help)"

// guestInfoArgsError is what is wrong with vmchamp-info's arguments, given
// the arguments, the flag parse error and the arguments left; "" if
// nothing. An unknown option is named as given (--x, not flag's -x).
func guestInfoArgsError(args []string, err error, rest []string) string {
	if err != nil {
		if opt, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: "); ok {
			for _, a := range args {
				if name, _, _ := strings.Cut(a, "="); strings.TrimLeft(name, "-") == strings.TrimLeft(opt, "-") {
					opt = name
					break
				}
			}
			return "unknown option " + opt
		}
		return err.Error()
	}
	if len(rest) > 0 {
		return "unexpected argument " + rest[0]
	}
	return ""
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
	err := fl.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(guestInfoUsage)
		os.Exit(0)
	}
	if msg := guestInfoArgsError(args, err, fl.Args()); msg != "" {
		fmt.Fprintf(os.Stderr, "error: %s\n  vmchamp-info --help\n", msg)
		os.Exit(2)
	}
	in, err := guest.GatherInfo()
	if errors.Is(err, guest.ErrNotMachine) {
		fmt.Fprintln(os.Stderr, "error: not in a vmchamp machine")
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

// runGuestDesktop is vmchamp-desktop: exits 2 on wrong usage, 3 from
// status when the desktop does not run, 1 on an error.
func runGuestDesktop(args []string) error {
	err := guest.Desktop(os.Stdout, args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, guest.ErrHelp):
		fmt.Print(guest.DesktopUsage)
		return nil
	case errors.Is(err, guest.ErrUsage):
		fmt.Fprint(os.Stderr, guest.DesktopUsage)
		os.Exit(2)
	case errors.Is(err, guest.ErrDesktopStopped):
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
	}
	os.Exit(1)
	return nil
}

func runGuestPlasma(args []string) error {
	err := guest.Plasma(os.Stdout, args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, guest.ErrHelp):
		fmt.Print(guest.PlasmaUsage)
		return nil
	case errors.Is(err, guest.ErrUsage):
		fmt.Fprint(os.Stderr, guest.PlasmaUsage)
		os.Exit(2)
	case errors.Is(err, guest.ErrPlasmaStopped):
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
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

// runInoded runs until SIGTERM from systemd.
func runInoded(ctx context.Context, args []string) error {
	fl := newFlags("internal inoded")
	parseFlags(fl, args)
	if fl.NArg() != 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	if err := checkVM("inoded"); err != nil {
		return err
	}
	limit := guest.ShareFiles()
	if limit == 0 {
		return fmt.Errorf("no %s on the kernel command line", guest.CmdlineShareFiles)
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer cancel()
	guest.NewInoded(limit).Run(ctx, os.Stdout)
	return nil
}

var inGuest = map[string]bool{"container-boot": true, "container-limits": true, "container-usb": true, "guest": true, "reclaimd": true, "inoded": true}

// guestTheme uses the prompt's theme, never auto, so nothing in the machine
// queries the terminal.
func guestTheme() { ui.SetTheme(guest.Theme()) }
