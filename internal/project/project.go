// Package project finds the project vmchamp works on: the given directory,
// never one above it (that would mount the parent). A scratch machine has
// no directory and mounts nothing.
package project

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Project struct {
	Dir  string // absolute project directory, mounted at /work; "" for a scratch machine
	Name string // VM name suffix, ssh alias
	User string // VM user
	UID  int
	GID  int // the user's primary group: the host user's, even where it is not UID
}

var nameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// Find returns the project for dir.
func Find(dir string) (*Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(dir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	return At(dir), nil
}

// At is the project of the absolute dir, which may no longer exist.
func At(dir string) *Project {
	p := &Project{Dir: dir, Name: Sanitize(filepath.Base(dir), "project")}
	p.User, p.UID, p.GID = vmUser()
	return p
}

// Scratch is the scratch machine name: no directory, nothing mounted.
func Scratch(name string) *Project {
	p := &Project{Name: name}
	p.User, p.UID, p.GID = vmUser()
	return p
}

// LoginName is the login machine's name (vmchamp auth): vmchamp's own
// machine, which no project or scratch machine may have. Its machine is
// VM() as any: vmchamp-vmchamp-auth, so a scratch machine auth made before
// stays the user's.
const LoginName = "vmchamp-auth"

// Login is the login machine: a scratch machine whose files are vmchamp's
// own (paths.go: loginDir).
func Login() *Project { return Scratch(LoginName) }

// IsLogin tells whether p is the login machine (a project directory of
// that name is not: Reserved).
func (p *Project) IsLogin() bool { return p.Dir == "" && p.Name == LoginName }

// BuilderName is the builder vm's name (engine.QBuilderName), and
// BootstrapName the name of the VM that makes its disk: vmchamp's own.
// Their runtime dirs are keyed by these names, as a vm machine's by VM().
const (
	BuilderName   = "vmchamp-builder"
	BootstrapName = BuilderName + "-bootstrap"
)

// Reserved tells whether name is vmchamp's own, never a project's or a
// scratch machine's (ReservedWhy).
func Reserved(name string) bool { return ReservedWhy(name) != "" }

// ReservedWhy says why name is vmchamp's own, "" if it is not: it is
// the login machine's or the builder vm's name, or the machine it would
// give (VM) is a VM of vmchamp: builder in the default setup.
func ReservedWhy(name string) string {
	switch name {
	case LoginName:
		return name + " is the login machine of vmchamp auth"
	case BuilderName:
		return name + " is the builder vm"
	}
	switch vm := machinePrefix() + name; vm {
	case BuilderName:
		return "the name " + name + " gives the machine " + vm + ", the name of the builder vm"
	case BootstrapName:
		return "the name " + name + " gives the machine " + vm + ", the VM that makes the builder"
	}
	return ""
}

// IsFile tells whether path is a regular file, after symlinks.
func IsFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// RandomName is a name for a new scratch machine.
func RandomName() string {
	b := make([]byte, 2)
	rand.Read(b)
	return "scratch-" + hex.EncodeToString(b)
}

// ValidName tells whether s can name a machine (as Sanitize makes them).
func ValidName(s string) bool { return nameRe.MatchString(s) }

// VM is the name of the project's machine (a VM or a container):
// vmchamp-NAME in the default setup, vmchamp-ID-NAME in another one
// (SetupID), so the setups of one user never share a machine on one
// engine or in one runtime dir.
func (p *Project) VM() string { return machinePrefix() + p.Name }

// NameOf is the project name in the machine name vm (the inverse of VM);
// vm itself if it is not named like a machine of this setup.
func NameOf(vm string) string { return strings.TrimPrefix(vm, machinePrefix()) }

const vmPrefix = "vmchamp-"

// machinePrefix starts the names of this setup's machines.
func machinePrefix() string {
	if id := SetupID(); id != "" {
		return vmPrefix + id + "-"
	}
	return vmPrefix
}

// DefaultUser is the machine user's name unless the config's user= names
// another. Not the host's, so a user@machine prompt never looks like the
// host.
const DefaultUser = "champ"

// UserName is the machine user's name for new projects; main sets it
// from ConfigFile.
var UserName = DefaultUser

// vmUser is UserName with the host user's uid and primary gid, so files
// in the mounted project and home keep their owner (virtiofsd and
// Podman's keep-id map only these). main refuses root on the host, so the
// uid is never 0.
func vmUser() (string, int, int) {
	return UserName, os.Getuid(), os.Getgid()
}

// Sanitize turns s into a name valid for containers, users and ssh aliases:
// lowercase, [a-z0-9_-], starting with a letter or _, at most 32 chars.
func Sanitize(s, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	n := strings.Trim(b.String(), "-")
	if len(n) > 32 {
		n = strings.TrimRight(n[:32], "-")
	}
	if !nameRe.MatchString(n) {
		return fallback
	}
	return n
}

// VMHome is the user's home inside the VM (useradd's default).
func (p *Project) VMHome() string { return "/home/" + p.User }
