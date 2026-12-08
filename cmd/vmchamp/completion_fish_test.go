package main

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFishCompletion(t *testing.T) {
	var b strings.Builder
	if err := fishCompletion(&b, compFixture()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	up := `'__vmchamp_using \'up\'; and not __fish_contains_opt help`
	for _, want := range []string{
		"complete -c vmchamp -f\n",
		`complete -c vmchamp -n __fish_use_subcommand -l version -d 'print vmchamp\'s version'`,
		`complete -c vmchamp -n __fish_use_subcommand -a up -d 'start it: "now" [fast] $HOME \'x\''`,
		`complete -c vmchamp -n __fish_use_subcommand -a completion -d 'print a completion script'`,
		"complete -c vmchamp -n " + up + `' -l help -d 'show help'`,
		"complete -c vmchamp -n " + up + `; and not __fish_contains_opt \'rebuild\'' -l 'rebuild' -d 'rebuild first'`,
		`-l 'cpus' -r -F -d 'cpus: "n" [1-8] $X \'y\''`,
		"function __vmchamp_using\n",
		`complete -c vmchamp -n '__vmchamp_using \'help\'; and not __fish_contains_opt help; and not __fish_seen_subcommand_from \'up\' \'completion\'' -a up -d 'start it: "now" [fast] $HOME \'x\''`,
		`complete -c vmchamp -n '__vmchamp_using \'completion\'; and not __fish_contains_opt help; and not __fish_seen_subcommand_from \'bash\' \'zsh\' \'fish\'' -a zsh`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "second line") {
		t.Error("usage not cut to its first line")
	}
}

func TestFishArg(t *testing.T) {
	for in, want := range map[string]string{
		"up":   "up",
		"a b":  `'\'a b\''`,
		`a'$b`: `'\'a\\\'$b\''`,
	} {
		if got := fishArg(in); got != want {
			t.Errorf("fishArg(%q) = %s, want %s", in, got, want)
		}
	}
}

// fishComplete gives what fish's complete -C offers for each line, in
// dir (the script's if "") with the script for cmds, after fish -n of it.
func fishComplete(t *testing.T, cmds []compCommand, dir string, lines ...string) []string {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("no fish")
	}
	var b strings.Builder
	if err := fishCompletion(&b, cmds); err != nil {
		t.Fatal(err)
	}
	sdir := t.TempDir()
	script := filepath.Join(sdir, "vmchamp.fish")
	os.WriteFile(script, []byte(b.String()), 0o644)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(fish, append([]string{"--no-config"}, args...)...)
		cmd.Env = append(os.Environ(), "HOME="+sdir, "XDG_CONFIG_HOME="+sdir, "XDG_DATA_HOME="+sdir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fish %q: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("-n", script)
	var got []string
	for _, line := range lines {
		got = append(got, run("-c", "cd $argv[1]; source $argv[2]; complete -C $argv[3]", cmp.Or(dir, sdir), script, line))
	}
	return got
}

// TestFishReal checks the script with a real fish, if there is one: syntax,
// and the candidates of a few lines (complete -C).
func TestFishReal(t *testing.T) {
	fishComplete(t, compCommands(), "") // syntax
	cases := []struct{ line, want, not string }{
		{"vmchamp ", "up\tstart it: \"now\" [fast] $HOME 'x'", "--help\t"},
		{"vmchamp up --", "--cpus\tcpus: \"n\" [1-8] $X 'y'", `\`},
		{"vmchamp up --rebuild --", "--cpus", "--rebuild"},
		{"vmchamp up --help --", "", "--"},
		{"vmchamp up --cpus ", "vmchamp.fish", "--"}, // a value: files, no options
		{"vmchamp up --cpus=", "--cpus=vmchamp.fish", ""},
		{"vmchamp up --cpus 4 --", "--rebuild", "--cpus"},
		{"vmchamp help ", "completion\tprint a completion script", "--help"},
		{"vmchamp help up ", "", "up"},
		{"vmchamp help up --", "--help", ""}, // options after it too
		{"vmchamp completion ", "fish", ""},
		{"vmchamp completion zsh ", "", "bash"},
		{"vmchamp completion zsh --", "--help", ""},
	}
	var lines []string
	for _, c := range cases {
		lines = append(lines, c.line)
	}
	for i, got := range fishComplete(t, compFixture(), "", lines...) {
		checkHits(t, cases[i].line, got, cases[i].want, cases[i].not)
	}
}

// An option's values (no files) and the first positional, described.
func TestFishCompletionValues(t *testing.T) {
	descs := map[string]string{"user": "the name of the user in every machine", "edit": "open the file in the editor"}
	var b strings.Builder
	if err := fishCompletion(&b, []compCommand{{name: "conf", flags: []compFlag{{name: "set", usage: "set it", values: []string{"user"}}},
		args: []string{"user", "edit"}, descs: descs}}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	cond := `'__vmchamp_using \'conf\'; and not __fish_contains_opt help; and not __fish_seen_subcommand_from \'user\' \'edit\'`
	// Options also after the positional (conf user --set).
	optCond := `'__vmchamp_using \'conf\'; and not __fish_contains_opt help`
	for _, want := range []string{
		"complete -c vmchamp -n " + optCond + `' -l help -d 'show help'`,
		optCond + `; and begin; not __fish_contains_opt \'set\'; or __fish_prev_arg_in \'--set\'; end' -l 'set' -r -f -a '(printf \'%s\\\\t%s\\\\n\' \'user\' \'the name of the user in every machine\')' -d 'set it'`,
		"complete -c vmchamp -n " + cond + `' -a user -d 'the name of the user in every machine'`,
		"complete -c vmchamp -n " + cond + `' -a edit -d 'open the file in the editor'`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if got, want := fishDescribed([]string{"a"}, map[string]string{"a": "it's"}), `(printf '%s\\t%s\\n' 'a' 'it\'s')`; got != want {
		t.Errorf("fishDescribed = %s, want %s", got, want)
	}
}
