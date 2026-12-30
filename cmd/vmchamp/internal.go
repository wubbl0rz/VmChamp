package main

// vmchamp internal NAME runs commands vmchamp starts itself; hidden from
// help, the guide and completion.

import (
	"context"
	"fmt"
	"os"
)

func internalCommands() map[string]func(context.Context, []string) error {
	return map[string]func(context.Context, []string) error{
		"bridge":           runBridge,       // started by start
		"ssh-stdio":        sshStdio,        // ssh's ProxyCommand
		"netd":             runNetd,         // a machine's network
		"netd-caged":       runNetdCaged,    // its half that sees the guest's traffic, confined
		"vsockd":           runVsockd,       // a vm machine's vsock device
		"confine":          runConfine,      // vsockd's and virtiofsd's sandbox
		"consoled":         runConsoled,     // a vm machine's console log
		"tap":              runTap,          // a container's tap client
		"container-boot":   containerBoot,   // a Docker machine's boot step
		"container-limits": containerLimits, // a rootless Podman machine's per-user limits
		"container-usb":    containerUSB,    // a container machine's USB device nodes
		"guest":            runGuest,        // a machine's tools
		"reclaimd":         runReclaimd,     // a vm machine's cache reclaim
		"inoded":           runInoded,       // a vm machine's limit of cached files
		"complete":         runComplete,     // the shells' completion asks it
		"fork-receive":     forkReceive,     // the target's end of vmchamp fork (over ssh)
		"manpages":         runManpages,     // the packages' man pages, from the guide
		"popup":            runPopup,        // the bridge's question window (X11)
		"desktop-view":     runDesktopView,  // start --desktop's viewer and its forward
		"gpu-paste":        runGPUPaste,     // the GPU viewer's paste into the machine
		"gpu-copy":         runGPUCopy,      // the machine's copies for the GPU viewer
		"desktop-clip":     runDesktopClip,  // the clipboard of a Mac vm's screen viewer
		"login-start":      loginStart,      // auth's start of the login machine
		"login-make":       loginMake,       // its first start
		"login-stop":       loginStop,       // its stop
		"nfs-serve":        runNFSServe,     // mounts open on a Mac
	}
}

// internalCommand exits 2 for an unknown name.
func internalCommand(args []string) (func(context.Context, []string) error, []string) {
	if len(args) > 0 {
		if cmd, ok := internalCommands()[args[0]]; ok {
			return cmd, args
		}
	}
	fmt.Fprintln(os.Stderr, "vmchamp internal: only vmchamp itself uses it")
	os.Exit(2)
	return nil, nil
}
