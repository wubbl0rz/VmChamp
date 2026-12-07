package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// configEnv points vmchamp's config at a temp dir and returns the file.
func configEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("NO_COLOR", "1")
	return filepath.Join(dir, "vmchamp", "config")
}

// vmchamp self config: list, get, set, unset, through main.
func TestConfigCommand(t *testing.T) {
	path := configEnv(t)
	run := func(args ...string) (string, string, int) {
		t.Helper()
		out, errOut, code := runMain(t, append([]string{"self", "config"}, args...)...)
		return out, errOut, code
	}
	// No file: the defaults, the file not made.
	out, _, code := run()
	if code != 0 || !strings.Contains(out, "user               champ · default · the name of the user in every machine") || !strings.Contains(out, path+" (none yet)") {
		t.Errorf("list: %d %q", code, out)
	}
	if out, _, code := run("user"); code != 0 || out != "champ\n" {
		t.Errorf("get: %d %q", code, out)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("list or get made the file")
	}
	// Set: file and dir made, the consequence said.
	out, _, code = run("user", "bob")
	if code != 0 || !strings.Contains(out, "user: champ → bob") || !strings.Contains(out, "every machine outdated") {
		t.Errorf("set: %d %q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != "user=bob\n" {
		t.Errorf("file %q", b)
	}
	if out, _, _ := run(); !strings.Contains(out, "user               bob · from the file · ") {
		t.Errorf("list after set: %q", out)
	}
	// The same again: no consequence.
	if out, _, code := run("user", "bob"); code != 0 || out != "user is bob already\n" {
		t.Errorf("set again: %d %q", code, out)
	}
	// The user's file stays as it is, but the one line.
	os.WriteFile(path, []byte("# mine\n\n  user = alice\n# end\n"), 0o600)
	os.Chmod(path, 0o600)
	if _, _, code := run("user", "carol"); code != 0 {
		t.Fatalf("set: %d", code)
	}
	if b, _ := os.ReadFile(path); string(b) != "# mine\n\n  user = carol\n# end\n" {
		t.Errorf("file %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	// Invalid values and unknown keys are refused, the file untouched.
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"user", "root"}, 1, `user: "root" is a system user`},
		{[]string{"user", "Bob"}, 1, `user: "Bob" is not a Linux user name`},
		{[]string{"user", ""}, 1, "user: empty"},
		{[]string{"foo"}, 2, `unknown key "foo": the keys are user, virtiofsd_sandbox, theme`},
		{[]string{"foo", "x"}, 2, `unknown key "foo"`},
		{[]string{"--unset", "foo"}, 2, `unknown key "foo"`},
		{[]string{"--unset", "user", "x"}, 2, "--unset takes the key alone"},
		{[]string{"user", "a", "b"}, 2, `unexpected arguments ["b"]`},
		{[]string{"edit", "x"}, 2, `unexpected arguments ["x"]`},
	} {
		_, errOut, code := run(c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: %d %q, want %d %q", c.args, code, errOut, c.code, c.want)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "# mine\n\n  user = carol\n# end\n" {
		t.Errorf("file changed: %q", b)
	}
	// Unset: the line goes, the rest stays.
	out, _, code = run("--unset", "user")
	if code != 0 || !strings.Contains(out, "user: carol → champ (default)") || !strings.Contains(out, "outdated") {
		t.Errorf("unset: %d %q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != "# mine\n\n# end\n" {
		t.Errorf("file %q", b)
	}
	if out, _, code := run("--unset=user"); code != 0 || out != "user is not set: it has its default, champ\n" {
		t.Errorf("unset again: %d %q", code, out)
	}
	// Duplicates: the last one is set, the others named.
	os.WriteFile(path, []byte("user=a\nuser=b\n"), 0o644)
	if out, _, _ := run("user", "dave"); !strings.Contains(out, "user is set on line 1 too. The last line counts: it has dave now") || !strings.Contains(out, "user: b → dave") {
		t.Errorf("duplicates: %q", out)
	}
	if b, _ := os.ReadFile(path); string(b) != "user=a\nuser=dave\n" {
		t.Errorf("file %q", b)
	}
	// A file that does not read: list and get say so, pointing at edit;
	// set fixes the key's own bad line, but refuses with another one.
	os.WriteFile(path, []byte("user=root\n"), 0o644)
	if _, errOut, code := run(); code != 1 || !strings.Contains(errOut, "line 1: user:") || !strings.Contains(errOut, "vmchamp self config edit") {
		t.Errorf("list broken: %d %q", code, errOut)
	}
	if _, _, code := run("user", "erin"); code != 0 {
		t.Errorf("set over a bad value: %d", code)
	}
	os.WriteFile(path, []byte("user=erin\nnokey\n"), 0o644)
	if _, errOut, code := run("user", "frank"); code != 1 || !strings.Contains(errOut, "line 2: want key=value") {
		t.Errorf("set with another bad line: %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(path); string(b) != "user=erin\nnokey\n" {
		t.Errorf("file changed: %q", b)
	}
	// Other host commands fail on it, pointing at self config edit.
	if _, errOut, code := runMain(t, "ls"); code != 1 || !strings.Contains(errOut, "line 2: want key=value") || !strings.Contains(errOut, "vmchamp self config edit") {
		t.Errorf("ls: %d %q", code, errOut)
	}
}

// vmchamp self config edit: a new file is the template; after the editor,
// a change is said, a file that does not read is an error (no terminal:
// no second try).
func TestConfigEdit(t *testing.T) {
	path := configEnv(t)
	dir := t.TempDir()
	ed := func(name, script string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755)
		return p
	}
	cmd := func(editor string) (string, int) {
		t.Helper()
		c := exec.Command(os.Args[0], "self", "config", "edit")
		c.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "VISUAL=", "EDITOR="+editor)
		out, err := c.CombinedOutput()
		code := 0
		if err != nil {
			code = c.ProcessState.ExitCode()
		}
		return string(out), code
	}
	seen := filepath.Join(dir, "seen")
	out, code := cmd(ed("ok", `cp "$1" `+seen+`; echo user=gina >> "$1"`))
	if code != 0 || !strings.Contains(out, "user: champ → gina") || !strings.Contains(out, "outdated") {
		t.Errorf("edit: %d %q", code, out)
	}
	if b, _ := os.ReadFile(seen); !strings.Contains(string(b), "#user=champ") {
		t.Errorf("template %q", b)
	}
	// Nothing changed: nothing said.
	if out, code := cmd("true"); code != 0 || out != "" {
		t.Errorf("unchanged: %d %q", code, out)
	}
	out, code = cmd(ed("bad", `echo bogus=1 >> "$1"`))
	if code != 1 || !strings.Contains(out, path+": line 14: bogus: unknown key") || !strings.Contains(out, "does not read") {
		t.Errorf("bad edit: %d %q", code, out)
	}
}

// The completion of self config: the keys (with descriptions) and
// edit, --unset with the keys, a key's values; self's commands, each
// one's options.
func TestConfigCompletion(t *testing.T) {
	if c := findComp(t, compCommands(), "self"); c.dynamic != "internal complete self" {
		t.Errorf("self completes by %q", c.dynamic)
	}
	words := func(ws ...string) []string {
		var b strings.Builder
		selfComplete(t.Context(), &b, ws)
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if w, d, _ := strings.Cut(l, "\t"); w != "" {
				if strings.HasPrefix(w, "--") && w != "--help" && d == "" {
					t.Errorf("%q: %s without a description", ws, w)
				}
				out = append(out, w)
			}
		}
		return out
	}
	for _, c := range []struct {
		words []string
		want  []string
	}{
		{[]string{""}, selfNames()},
		{[]string{"co"}, []string{"config"}},
		{[]string{"config", ""}, []string{"user", "virtiofsd_sandbox", "theme", "edit"}},
		{[]string{"config", "user", ""}, []string{"champ"}},
		{[]string{"config", "virtiofsd_sandbox", ""}, []string{"namespace", "confine"}},
		{[]string{"config", "virtiofsd_sandbox", "c"}, []string{"confine"}},
		{[]string{"config", "user", "bob", ""}, nil},
		{[]string{"config", "edit", ""}, nil},
		{[]string{"config", "--unset", ""}, []string{"user", "virtiofsd_sandbox", "theme"}},
		{[]string{"config", "--unset", "user", ""}, nil},
		{[]string{"config", "--"}, []string{"--unset", "--help"}},
		{[]string{"upgrade", "--"}, []string{"--check", "--help"}},
		{[]string{"rebuild", "debian-s"}, []string{"debian-sid"}},
		{[]string{"rebuild", "debian", "debian"}, []string{"debian-oldstable", "debian-testing", "debian-sid"}},
		{[]string{"rebuild", "--verbose", "fedora", "fed"}, []string{"fedora-rawhide"}},
		{[]string{"rebuild", "--"}, []string{"--verbose", "--help"}},
		{[]string{"uninstall", "--yes", "--"}, []string{"--keep-homes", "--stop", "--help"}},
		{[]string{"status", ""}, nil},
		{[]string{"nope", ""}, nil},
	} {
		if got := words(c.words...); !slices.Equal(got, c.want) {
			t.Errorf("self %q: %q, want %q", c.words, got, c.want)
		}
	}
}

// config is no command of its own: self config is.
func TestConfigNotTopLevel(t *testing.T) {
	configEnv(t)
	if _, stderr, code := runMain(t, "config"); code != 2 || !strings.Contains(stderr, `unknown command "config"`) {
		t.Errorf("config: exit %d, %q", code, stderr)
	}
	if out, _, code := runMain(t, "self", "config", "user"); code != 0 || out != "champ\n" {
		t.Errorf("self config user: exit %d, %q", code, out)
	}
	for _, args := range [][]string{{"self", "config", "--help"}, {"help", "self", "config"}, {"self", "config", "edit", "--help"}} {
		out, _, code := runMain(t, args...)
		if code != 0 || !strings.Contains(out, "vmchamp self config") {
			t.Errorf("%q: exit %d, %q", args, code, out)
		}
	}
	if out, _, _ := runMain(t, "self", "config", "edit", "--help"); !strings.Contains(out, "Usage: vmchamp self config edit") {
		t.Errorf("self config edit --help: %q", out)
	}
}
