package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

func TestLoadDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	c, err := Load(path)
	if err != nil || c.User != project.DefaultUser || project.DefaultUser != "champ" {
		t.Fatalf("no file: %+v, %v", c, err)
	}
	// Comments and blank lines only: the defaults too.
	if c, err := Parse([]byte("# vmchamp\n\n  # user = \"x\"\n")); err != nil || c.User != "champ" {
		t.Errorf("comments: %+v, %v", c, err)
	}
}

func TestParseUser(t *testing.T) {
	for _, u := range []string{"alice", "_x", "a-b_9", strings.Repeat("a", 32)} {
		if c, err := Parse([]byte("# mine\nuser = \"" + u + "\"\n")); err != nil || c.User != u {
			t.Errorf("user=%s: %+v, %v", u, c, err)
		}
	}
	if c, err := Parse([]byte(" user = \"bob\" # mine\n")); err != nil || c.User != "bob" {
		t.Errorf("spaces: %+v, %v", c, err)
	}
	for _, u := range []string{"", "Bob", "9a", "a b", "a.b", strings.Repeat("a", 33), "root", "daemon", "sshd", "nobody",
		"systemd-network", "systemd-foo", "messagebus", "_apt", "polkitd", "dbus", "ubuntu", "docker", "sudo", "wheel"} {
		_, err := Parse([]byte("\nuser = \"" + u + "\"\n"))
		if err == nil || !strings.HasPrefix(err.Error(), "line 2: user: ") {
			t.Errorf("user=%q: %v, want an error on line 2", u, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"user = \"alice\"\nfoo = \"1\"\n": "line 2: foo: unknown key: the keys are user, virtiofsd_sandbox, theme, mounts",
		"user = alice\n":                  "line 1: unexpected character U+0061 'a' at start of value (a string goes in quotes: \"x\")",
		"\nuser = 1\n":                    "line 2: user: want a string in quotes, as \"x\", not a number",
	} {
		if _, err := Parse([]byte(in)); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	// Load names the file.
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("user = \"root\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.HasPrefix(err.Error(), path+": line 1: user: ") {
		t.Errorf("Load: %v", err)
	}
}

// ConfigFile follows XDG_CONFIG_HOME.
func TestConfigFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/conf")
	if p, err := project.ConfigFile(); err != nil || p != "/x/conf/vmchamp/config.toml" {
		t.Errorf("ConfigFile = %q, %v", p, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/h")
	if p, err := project.ConfigFile(); err != nil || p != "/h/.config/vmchamp/config.toml" {
		t.Errorf("ConfigFile = %q, %v", p, err)
	}
}

// virtiofsd_sandbox: namespace (the default) or confine, nothing else.
func TestParseVirtiofsdSandbox(t *testing.T) {
	if c := Default(); c.VirtiofsdSandbox != VirtiofsdNamespace {
		t.Errorf("default %q", c.VirtiofsdSandbox)
	}
	if c, err := Parse([]byte("virtiofsd_sandbox = \"confine\"\n")); err != nil || c.VirtiofsdSandbox != VirtiofsdConfine {
		t.Errorf("confine: %+v, %v", c, err)
	}
	for _, v := range []string{"", "none", "Confine", "chroot"} {
		if _, err := Parse([]byte("virtiofsd_sandbox = \"" + v + "\"\n")); err == nil || !strings.HasPrefix(err.Error(), "line 1: virtiofsd_sandbox: ") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// theme: auto (the default), dark or light, nothing else.
func TestParseTheme(t *testing.T) {
	if c := Default(); c.Theme != "auto" {
		t.Errorf("default %q", c.Theme)
	}
	for _, v := range []string{"auto", "dark", "light"} {
		if c, err := Parse([]byte("theme = \"" + v + "\"\n")); err != nil || c.Theme != v {
			t.Errorf("%s: %+v, %v", v, c, err)
		}
	}
	for _, v := range []string{"", "Light", "solarized", "bright"} {
		if _, err := Parse([]byte("theme = \"" + v + "\"\n")); err == nil || !strings.HasPrefix(err.Error(), "line 1: theme: ") {
			t.Errorf("%q: %v", v, err)
		}
	}
}
