// Package project finds the project vmchamp works on. There is no config
// file in the project: the project is the given directory, never one above it (that would
// mount the parent). The machine's name is
// the directory name unless setup gave it another; the VM user is
// UserName (vmchamp's own config, DefaultUser) with the host user's uid and
// primary gid (so files in the mounted project keep their owner and group). A
// scratch machine (Scratch) has no directory: nothing is mounted.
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

// At is the project of the absolute dir, which need not be there any more:
// for a machine whose directory is gone.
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

// VM is the name of the project's machine (a VM or a container).
func (p *Project) VM() string { return vmPrefix + p.Name }

// NameOf is the project name in the machine name vm (the inverse of VM).
func NameOf(vm string) string { return strings.TrimPrefix(vm, vmPrefix) }

const vmPrefix = "vmchamp-"

// DefaultUser is the machine user's name, on every Linux and backend,
// unless vmchamp's config (ConfigFile, user=) names another: not the
// host's, which stays out of machines (and a user@machine prompt does not
// look like the host).
const DefaultUser = "champ"

// UserName is the machine user's name of the projects At, Find and
// Scratch make: DefaultUser, or what main read from ConfigFile before.
var UserName = DefaultUser

// vmUser is the machine user: UserName with the host user's uid and
// primary gid, so that files in the mounted project and home keep their
// owner and group (virtiofsd maps only these two; rootless Podman's
// keep-id maps them to themselves). main refuses root on the host, so the
// uid is never 0 for a machine.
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
