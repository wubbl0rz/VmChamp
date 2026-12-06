package main

import (
	"errors"
	"os"
	"slices"
)

// geteuid is os.Geteuid; tests set another.
var geteuid = os.Geteuid

// rootOK are the commands that may run as root: those that touch no
// machine, project, settings or cache (completion, skill), and internal:
// what runs in a machine (inGuest) or what vmchamp starts itself (start
// and the rest refuse root before them). Every other command refuses
// root, see notAsRoot.
var rootOK = map[string]bool{"completion": true, "skill": true, "internal": true}

// selfUpgradeArgs tells vmchamp self upgrade, which may run as root (a
// vmchamp in /usr/local/bin): it touches only its own executable, no
// machine, project, settings or cache.
func selfUpgradeArgs(cmd string, args []string) bool {
	return cmd == "self" && len(args) > 0 && args[0] == "upgrade"
}

// selfConfigArgs tells vmchamp self config, which reads vmchamp's
// config file itself (edit fixes one that does not read).
func selfConfigArgs(cmd string, args []string) bool {
	return cmd == "self" && len(args) > 0 && args[0] == "config"
}

// notAsRoot is the error for command cmd with args run as root, nil if
// it may run so: as root the machine's files in /work and its home would
// belong to root, while the machine user is not root (QEMU, virtiofsd and
// netd should not run as root either). Help pages are fine.
func notAsRoot(cmd string, args []string) error {
	if geteuid() != 0 || rootOK[cmd] || selfUpgradeArgs(cmd, args) || slices.ContainsFunc(args, isHelp) {
		return nil
	}
	msg := "not as root: run vmchamp as your own user (in group kvm for vm machines; docker or podman for containers): as root the machine's files in /work and its home would belong to root"
	if os.Getenv("SUDO_USER") != "" {
		msg += " (drop sudo)"
	}
	return errors.New(msg)
}
