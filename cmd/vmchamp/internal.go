package main

// vmchamp internal NAME …: the commands vmchamp runs itself, not for
// the user. Hidden: not in the help, the guide nor the completion.

import (
	"context"
	"fmt"
	"os"
)

// internalCommands are the commands of vmchamp internal: what vmchamp
// starts (bridge, netd, vsockd, confine, consoled), what ssh runs (the
// ProxyCommand ssh-stdio), what runs in a machine (tap, container-boot,
// container-limits, guest, reclaimd: its units, its boot step, its
// tools), what the shells' completion asks (complete) and the desktop
// proof of concept (desktop).
func internalCommands() map[string]func(context.Context, []string) error {
	return map[string]func(context.Context, []string) error{
		"bridge":           runBridge,       // started by start
		"ssh-stdio":        sshStdio,        // ssh's ProxyCommand
		"netd":             runNetd,         // a machine's network
		"vsockd":           runVsockd,       // a vm machine's vsock device
		"confine":          runConfine,      // vsockd's and virtiofsd's sandbox
		"consoled":         runConsoled,     // a vm machine's console log
		"tap":              runTap,          // a container's tap client
		"container-boot":   containerBoot,   // a Docker machine's boot step
		"container-limits": containerLimits, // a rootless Podman machine's per-user limits
		"guest":            runGuest,        // a machine's tools
		"reclaimd":         runReclaimd,     // a vm machine's cache reclaim
		"complete":         runComplete,     // the shells' completion asks it
		"fork-receive":     forkReceive,     // the target's end of vmchamp fork (over ssh)
		"desktop":          runDesktop,      // the desktop proof of concept (a VNC desktop in a machine)
	}
}

// internalCommand is the command of vmchamp internal args and the
// arguments it runs with (its name first). Without a known name it
// says the command is for vmchamp's own use and exits 2.
func internalCommand(args []string) (func(context.Context, []string) error, []string) {
	if len(args) > 0 {
		if cmd, ok := internalCommands()[args[0]]; ok {
			return cmd, args
		}
	}
	fmt.Fprintln(os.Stderr, "vmchamp internal: for vmchamp's own use")
	os.Exit(2)
	return nil, nil
}
