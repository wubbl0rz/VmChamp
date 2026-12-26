package main

import (
	"errors"
	"os"
	"slices"
)

// geteuid is os.Geteuid; tests replace it.
var geteuid = os.Geteuid

// rootOK are the commands that may run as root: those that touch no
// machine, project, settings or cache, and internal (runs in a machine or
// is started by vmchamp after its own root check).
var rootOK = map[string]bool{"help": true, "completion": true, "skill": true, "internal": true}

// selfUpgradeArgs reports self upgrade, which may run as root (a vmchamp
// in /usr/local/bin): it touches only its own executable.
func selfUpgradeArgs(cmd string, args []string) bool {
	return cmd == "self" && len(args) > 0 && args[0] == "upgrade"
}

// selfConfigArgs reports self config, which reads the config itself so
// that edit can fix a broken one.
func selfConfigArgs(cmd string, args []string) bool {
	return cmd == "self" && len(args) > 0 && args[0] == "config"
}

// notAsRoot refuses running cmd as root: files in /work and the home
// would belong to root, and QEMU, virtiofsd and netd should not run as
// root either. Help pages are fine.
func notAsRoot(cmd string, args []string) error {
	if geteuid() != 0 || rootOK[cmd] || selfUpgradeArgs(cmd, args) || slices.ContainsFunc(beforeDash(args), isHelp) {
		return nil
	}
	msg := "not as root: the files of the machine in /work and its home would belong to root; run vmchamp as your own user (in group kvm for vm machines, docker for containers)"
	if os.Getenv("SUDO_USER") != "" {
		msg += ", without sudo"
	}
	return errors.New(msg)
}
