package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/config"
)

func configEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("NO_COLOR", "1")
	return filepath.Join(dir, "vmchamp", "config.toml")
}

// self config list, get, set and unset through main.
func TestConfigCommand(t *testing.T) {
	path := configEnv(t)
	run := func(args ...string) (string, string, int) {
		t.Helper()
		out, errOut, code := runMain(t, append([]string{"self", "config"}, args...)...)
		return out, errOut, code
	}
	// No file: the defaults, and no file is made.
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
	// Set: file and dir made, the consequence reported.
	out, _, code = run("user=bob")
	if code != 0 || !strings.Contains(out, "user: champ → bob") || !strings.Contains(out, "hint: machines get the new user at their next start, which remakes them") {
		t.Errorf("set: %d %q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != "user = \"bob\"\n" {
		t.Errorf("file %q", b)
	}
	if out, _, _ := run(); !strings.Contains(out, "user               bob · from the file · ") {
		t.Errorf("list after set: %q", out)
	}
	if out, _, code := run("user=bob"); code != 0 || out != "user is already bob\n" {
		t.Errorf("set again: %d %q", code, out)
	}
	// Several at once: the file keeps its order, the new key last.
	out, _, code = run("theme=dark", "user=bob")
	if code != 0 || !strings.Contains(out, "theme: auto → dark") || !strings.Contains(out, "user is already bob") {
		t.Errorf("set two: %d %q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != "user = \"bob\"\ntheme = \"dark\"\n" {
		t.Errorf("file %q", b)
	}
	// A bad value (1) or bad use (2) is refused and the file untouched, also
	// for good pairs beside a bad one.
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"user=root"}, 1, `user: "root"`},
		{[]string{"theme=light", "user=root"}, 1, `user: "root"`},
		{[]string{"theme=blue"}, 1, `theme: "blue": want auto, dark or light`},
		{[]string{"foo"}, 2, `unknown key "foo": the keys are user, virtiofsd_sandbox, theme, mounts`},
		{[]string{"foo=1"}, 2, `unknown key "foo": the keys are user, virtiofsd_sandbox, theme, mounts`},
		{[]string{"--unset", "user", "x"}, 2, "--unset takes only the key"},
		{[]string{"user", "bob"}, 2, `"user" is no KEY=VALUE`},
		{[]string{"user=a", "user=b"}, 2, `user is given twice`},
	} {
		_, errOut, code := run(c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: %d %q, want %d %q", c.args, code, errOut, c.code, c.want)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "user = \"bob\"\ntheme = \"dark\"\n" {
		t.Errorf("file changed: %q", b)
	}
	run("--unset", "theme")
	out, _, code = run("--unset", "user")
	if code != 0 || !strings.Contains(out, "user: bob → champ (default)") || !strings.Contains(out, "remakes them") {
		t.Errorf("unset: %d %q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != "" {
		t.Errorf("file %q", b)
	}
	if out, _, code := run("--unset=user"); code != 0 || out != "user is already the default, champ\n" {
		t.Errorf("unset again: %d %q", code, out)
	}
	// Comments and the user's spacing stay.
	os.WriteFile(path, []byte("# mine\nuser   = \"a\" # old\n\n"), 0o644)
	if _, _, code := run("user=dave"); code != 0 {
		t.Errorf("set in a file of the user's: %d", code)
	}
	if b, _ := os.ReadFile(path); string(b) != "# mine\nuser   = \"dave\"\n\n" {
		t.Errorf("file %q", b)
	}
	// An unreadable file: list says so pointing at edit; set refuses.
	os.WriteFile(path, []byte("user = \"erin\"\nnokey\n"), 0o644)
	if _, errOut, code := run(); code != 1 || !strings.Contains(errOut, "line 2: expected '=' after key") || !strings.Contains(errOut, "vmchamp self config edit") {
		t.Errorf("list broken: %d %q", code, errOut)
	}
	if _, errOut, code := run("user=frank"); code != 1 || !strings.Contains(errOut, "line 2: expected '=' after key") || !strings.Contains(errOut, "\n  vmchamp self config edit") {
		t.Errorf("set with a bad line: %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(path); string(b) != "user = \"erin\"\nnokey\n" {
		t.Errorf("file changed: %q", b)
	}
	// Other host commands fail on it too, pointing at self config edit.
	if _, errOut, code := runMain(t, "ls"); code != 1 || !strings.Contains(errOut, "line 2: expected '=' after key") || !strings.Contains(errOut, "vmchamp self config edit") {
		t.Errorf("ls: %d %q", code, errOut)
	}
}

// self config edit: a new file starts from the template; a change is
// reported; an unreadable result is an error (no terminal: no retry).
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
	out, code := cmd(ed("ok", `cp "$1" `+seen+`; echo 'user = "gina"' >> "$1"`))
	if code != 0 || !strings.Contains(out, "user: champ → gina") || !strings.Contains(out, "remakes them") {
		t.Errorf("edit: %d %q", code, out)
	}
	if b, _ := os.ReadFile(seen); !strings.Contains(string(b), "# user = \"champ\"") {
		t.Errorf("template %q", b)
	}
	if out, code := cmd("true"); code != 0 || out != "" {
		t.Errorf("unchanged: %d %q", code, out)
	}
	out, code = cmd(ed("bad", `echo 'bogus = "1"' >> "$1"`))
	if code != 1 || !strings.Contains(out, path+": line 17: bogus: unknown key") ||
		strings.Count(out, "line 17") != 1 || !strings.Contains(out, "\n  vmchamp self config edit") {
		t.Errorf("bad edit: %d %q", code, out)
	}
	// Emptied: the template again, said on top and in the terminal;
	// closed so, saved without the note.
	os.WriteFile(path, []byte("user = \"gina\"\n"), 0o600)
	again := filepath.Join(dir, "again")
	out, code = cmd(ed("empty", `if [ -e `+again+` ]; then cp "$1" `+seen+`; else : > "$1"; touch `+again+`; fi`))
	if code != 0 || !strings.Contains(out, path+" emptied: the default is back in the editor") || !strings.Contains(out, "user: gina → champ") {
		t.Errorf("emptied: %d %q", code, out)
	}
	if b, _ := os.ReadFile(seen); string(b) != resetLines+string(config.Template()) {
		t.Errorf("given after emptying %q", b)
	}
	if b, _ := os.ReadFile(path); string(b) != string(config.Template()) {
		t.Errorf("saved %q", b)
	}
}

// self config completion: keys with descriptions and edit, --unset with the
// keys, a key's values; self's commands and their options.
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
		{[]string{""}, subcommandNames(selfCmds)},
		{[]string{"co"}, []string{"config"}},
		{[]string{"config", ""}, []string{"user=", "virtiofsd_sandbox=", "theme=", "mounts=", "edit"}},
		{[]string{"config", "user="}, []string{"user=champ"}},
		{[]string{"config", "virtiofsd_sandbox="}, []string{"virtiofsd_sandbox=namespace", "virtiofsd_sandbox=confine"}},
		{[]string{"config", "virtiofsd_sandbox=c"}, []string{"virtiofsd_sandbox=confine"}},
		{[]string{"config", "user=bob", ""}, []string{"virtiofsd_sandbox=", "theme=", "mounts="}},
		{[]string{"config", "user=bob", "th"}, []string{"theme="}},
		{[]string{"config", "user", ""}, nil},
		{[]string{"config", "nope="}, nil},
		{[]string{"config", "edit", ""}, nil},
		{[]string{"config", "--unset", ""}, []string{"user", "virtiofsd_sandbox", "theme", "mounts"}},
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

// self config's help, by each way to ask for it.
func TestConfigHelp(t *testing.T) {
	configEnv(t)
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
