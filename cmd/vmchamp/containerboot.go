package main

// vmchamp internal container-boot: hidden boot step of a container machine
// (engine.ContainerBoot), run by start from its read-only boot volume before
// systemd starts.

import (
	"context"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// containerBoot makes the given bind-mounted dirs (/work, the home)
// nosuid,nodev. --cgroup: only the root cgroup's hand-over, on an engine
// that starts systemd itself (engine.ContainerHandOver).
func containerBoot(_ context.Context, args []string) error {
	fl := newFlags("internal container-boot")
	cgroup := fl.Bool("cgroup", false, "")
	parseFlags(fl, args)
	if *cgroup {
		return engine.ContainerHandOver()
	}
	return engine.ContainerBoot(fl.Args())
}

// containerUSB makes a container machine's USB device nodes those given
// (engine.ContainerUSB); the bridge runs it privileged.
func containerUSB(_ context.Context, args []string) error {
	fl := newFlags("internal container-usb")
	parseFlags(fl, args)
	return engine.ContainerUSB(fl.Args())
}

// containerLimits sets the per-user limits of a rootless Podman machine's
// user namespace (engine.ContainerLimits); start runs it privileged.
func containerLimits(_ context.Context, args []string) error {
	fl := newFlags("internal container-limits")
	parseFlags(fl, args)
	return engine.ContainerLimits(fl.Args())
}
