// Package config is vmchamp's own settings, for every project: the file
// project.ConfigFile (~/.config/vmchamp/config.toml), TOML as the
// projects' settings files are, # starting a comment. The file is
// optional, each key too: what it leaves out is the default.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Config is what the file says, the defaults for what it does not.
type Config struct {
	// User is the machine user's name (project.DefaultUser): part of
	// what a machine is made of, so another name is a new machine.
	User string
	// VirtiofsdSandbox is how the virtiofsd of vm machines is
	// sandboxed: VirtiofsdNamespace or VirtiofsdConfine
	// (engine.VirtiofsdSandbox).
	VirtiofsdSandbox string
	// Theme is the colors of the network modes: ui.ThemeAuto (the
	// terminal's), ui.ThemeDark or ui.ThemeLight (ui.SetTheme).
	Theme string
	// Mounts are the extra host dirs of every machine (package mounts),
	// as the file has them: mounts.ParseList reads it.
	Mounts string
}

// The values of virtiofsd_sandbox.
const (
	// VirtiofsdNamespace: virtiofsd's own namespace sandbox (user, mount,
	// pid and net namespaces, pivot_root into the shared dir).
	VirtiofsdNamespace = "namespace"
	// VirtiofsdConfine: no namespaces, vmchamp internal confine (Landlock,
	// seccomp, no_new_privs) instead. Weaker: for a host whose AppArmor
	// refuses virtiofsd a user namespace where its profile cannot be
	// installed.
	VirtiofsdConfine = "confine"
)

// Key is a key of the file. Parse, vmchamp self config (list, get, set,
// unset, edit), its help and the shell completion all go by Keys: a new
// key is one entry there.
type Key struct {
	Name        string
	Description string // one line, for the list and the completion; no period
	Default     string
	// Validate says why a value cannot be the key's, nil if it can.
	Validate func(string) error
	// Values are candidates for the shell completion, if any.
	Values []string
	// Kind is the TOML type of the value: a string (the zero Kind) or
	// a list of strings (tomlkv.List; its text joined by commas).
	Kind tomlkv.Kind
	// Consequence is what a change of the value means, in whole
	// sentences: said after a change, and on the help page. "" for
	// nothing.
	Consequence string
	get         func(*Config) string
	set         func(*Config, string)
}

// Keys are the keys of the file, in the order vmchamp self config lists them.
var Keys = []Key{
	{
		Name:        "user",
		Description: "the name of the user in every machine",
		Default:     project.DefaultUser,
		Validate:    ValidUser,
		Values:      []string{project.DefaultUser},
		Consequence: "Another user makes every machine outdated. The next start of each one " +
			"replaces it. Its home on the host and /work stay. Until then a machine keeps its old user.",
		get: func(c *Config) string { return c.User },
		set: func(c *Config, v string) { c.User = v },
	},
	{
		Name:        "virtiofsd_sandbox",
		Description: "the sandbox of virtiofsd in vm machines: namespace, or the weaker confine",
		Default:     VirtiofsdNamespace,
		Validate: func(v string) error {
			if v != VirtiofsdNamespace && v != VirtiofsdConfine {
				return fmt.Errorf("%q: want %s or %s", v, VirtiofsdNamespace, VirtiofsdConfine)
			}
			return nil
		},
		Values: []string{VirtiofsdNamespace, VirtiofsdConfine},
		Consequence: "Each vm machine's virtiofsd gets the new sandbox at the machine's next start. " +
			"confine is for a host whose AppArmor refuses virtiofsd a user namespace. " +
			"It runs virtiofsd without namespaces, under Landlock and seccomp. " +
			"Landlock lets it reach only the files in the shared dir. " +
			"namespace with the AppArmor profile is better: vmchamp self status shows how to install it.",
		get: func(c *Config) string { return c.VirtiofsdSandbox },
		set: func(c *Config, v string) { c.VirtiofsdSandbox = v },
	},
	{
		Name:        "theme",
		Description: "the colors of the network modes: auto (asks the terminal), dark or light",
		Default:     ui.ThemeAuto,
		Validate: func(v string) error {
			if v != ui.ThemeAuto && v != ui.ThemeDark && v != ui.ThemeLight {
				return fmt.Errorf("%q: want %s, %s or %s", v, ui.ThemeAuto, ui.ThemeDark, ui.ThemeLight)
			}
			return nil
		},
		Values:      []string{ui.ThemeAuto, ui.ThemeDark, ui.ThemeLight},
		Consequence: "vmchamp's output takes the new colors at once, a machine's prompt and login greeting at its next start.",
		get:         func(c *Config) string { return c.Theme },
		set:         func(c *Config, v string) { c.Theme = v },
	},
	{
		Name:        "mounts",
		Description: "host dirs every machine gets, read-only unless :rw (vmchamp mounts add --global)",
		Default:     "",
		Kind:        tomlkv.List,
		Validate: func(v string) error {
			_, err := mounts.ParseList(v)
			return err
		},
		Consequence: "A vm machine takes the new mounts at its next start, a container machine is replaced then (its home and /work stay).",
		get:         func(c *Config) string { return c.Mounts },
		set:         func(c *Config, v string) { c.Mounts = v },
	},
}

// Lookup is the key of that name; the error names the known ones.
func Lookup(name string) (*Key, error) {
	for i := range Keys {
		if Keys[i].Name == name {
			return &Keys[i], nil
		}
	}
	return nil, fmt.Errorf("unknown key %q: the keys are %s", name, strings.Join(KeyNames(), ", "))
}

// KeyNames are the names of Keys.
func KeyNames() []string {
	names := make([]string, len(Keys))
	for i, k := range Keys {
		names[i] = k.Name
	}
	return names
}

// Get is the value of k in c.
func (k *Key) Get(c *Config) string { return k.get(c) }

// Default is the Config without a file.
func Default() *Config {
	c := &Config{}
	for _, k := range Keys {
		k.set(c, k.Default)
	}
	return c
}

// Load reads the file at path: Default if there is none. An error names
// the file and the line.
func Load(path string) (*Config, error) {
	b, err := ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ReadFile is the file at path, nil if there is none.
func ReadFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// Parse reads the file: TOML, top-level keys of string values; #
// starts a comment. An unknown key is an error, as is a bad value: the
// file is the user's own, written by hand. Errors name the line.
func Parse(b []byte) (*Config, error) {
	m, err := tomlkv.Decode(b)
	if err != nil {
		return nil, err
	}
	c := Default()
	names := slices.Collect(maps.Keys(m))
	slices.SortFunc(names, func(a, b2 string) int { return cmp.Compare(Origin(b, a), Origin(b, b2)) })
	for _, k := range names {
		key, err := Lookup(k)
		if err == nil {
			var v string
			if v, err = tomlkv.Text(key.Kind, m[k]); err == nil {
				err = key.Validate(v)
				key.set(c, v)
			}
		} else {
			err = fmt.Errorf("unknown key: the keys are %s", strings.Join(KeyNames(), ", "))
		}
		if err != nil {
			if n := Origin(b, k); n > 0 {
				return nil, fmt.Errorf("line %d: %s: %v", n, k, err)
			}
			return nil, fmt.Errorf("%s: %v", k, err)
		}
	}
	return c, nil
}

var userRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidUser says why name cannot be the machine user's, nil if it can:
// a Linux user name (lower case, [a-z_][a-z0-9_-], at most 32), not
// root nor a user or group the machines' Linuxes (or the features) have
// of their own, which useradd would refuse or the user would share.
func ValidUser(name string) error {
	switch {
	case name == "":
		return errors.New("empty: give a name; left out (--unset) it is " + project.DefaultUser)
	case !userRe.MatchString(name):
		return fmt.Errorf("%q is not a Linux user name: at most 32 lower case letters, digits, _ and -, starting with a letter or _", name)
	case slices.Contains(systemNames, name) || strings.HasPrefix(name, "systemd-"):
		return fmt.Errorf("%q is a system user or group in the machines: take another", name)
	}
	return nil
}

// systemNames are the users and groups of the machines' Linuxes (their
// base images with vmchamp's packages) and of the features: none can be
// the machine user's.
var systemNames = []string{
	"root", "daemon", "bin", "sys", "sync", "games", "man", "lp", "mail", "news", "uucp",
	"proxy", "www-data", "backup", "list", "irc", "gnats", "nobody", "nogroup", "_apt",
	"messagebus", "sshd", "_ssh", "ssh_keys", "polkitd", "dbus", "ubuntu", "adm", "tty",
	"disk", "kmem", "dialout", "fax", "voice", "cdrom", "floppy", "tape", "sudo", "audio",
	"dip", "operator", "src", "shadow", "utmp", "video", "sasl", "plugdev", "staff",
	"users", "input", "sgx", "kvm", "render", "wheel", "halt", "shutdown", "ftp", "tss",
	"lock", "mem", "log", "smmsp", "http", "alpm", "uuidd", "_talkd", "named", "network",
	"power", "proc", "rfkill", "scanner", "storage", "optical", "clock", "empower", "git",
	"utempter", "rpc", "rpcuser", "chrony", "_chrony", "unbound", "dnsmasq", "avahi",
	"rtkit", "pipewire", "geoclue", "colord", "printadmin", "docker", "dockremap", "podman",
	"lxd", "libvirt", "libvirt-qemu", "qemu", "containerd", "crontab", "netdev", "uidmap",
	"tcpdump", "saslauth", "ntp", "syslog", "landscape", "pollinate",
}
