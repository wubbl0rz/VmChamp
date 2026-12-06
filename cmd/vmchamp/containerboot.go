package main

// vmchamp internal container-boot: the boot step of a machine on Docker
// (engine.ContainerBoot). Hidden: not in docs, run by start in the
// machine, from its read-only boot volume, before its systemd starts.

import (
	"context"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// containerBoot is `vmchamp internal container-boot [dir...]`, the dirs the
// machine's bind mounts (/work, the home), made nosuid,nodev.
func containerBoot(_ context.Context, args []string) error {
	fl := newFlags("internal container-boot")
	parseFlags(fl, args)
	return engine.ContainerBoot(fl.Args())
}

// containerLimits is `vmchamp internal container-limits max_NAME=VALUE...`, run
// by start in a machine on rootless Podman, privileged, from its boot
// volume: the per-user limits of its user namespace
// (engine.ContainerLimits).
func containerLimits(_ context.Context, args []string) error {
	fl := newFlags("internal container-limits")
	parseFlags(fl, args)
	return engine.ContainerLimits(fl.Args())
}
