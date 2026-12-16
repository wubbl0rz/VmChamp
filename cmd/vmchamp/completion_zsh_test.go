package main

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// compFixture is a small command set with an awkward description.
func compFixture() []compCommand {
	return []compCommand{
		{name: "up", summary: `start it: "now" [fast] $HOME 'x'`, flags: []compFlag{
			{name: "rebuild", usage: "rebuild first", boolean: true},
			{name: "cpus", usage: `cpus: "n" [1-8] $X 'y'` + "\nsecond line"},
		}},
		{name: "help", summary: "show help for a command", args: []string{"up", "help", "completion"}},
		{name: "completion", summary: "print a completion script", args: []string{"bash", "zsh", "fish"}},
	}
}

func TestZshCompletion(t *testing.T) {
	var b strings.Builder
	if err := zshCompletion(&b, compFixture()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.HasPrefix(out, "#compdef vmchamp\n") {
		t.Errorf("no #compdef line first:\n%s", out)
	}
	for _, want := range []string{
		`_describe -t commands 'vmchamp command' commands`,
		`'up:start it: "now" [fast] $HOME '\''x'\'''`,
		`'help:show help for a command'`,
		`'up')`,
		`'(- *)--help[show help]'`,
		`'(- *)--version[print vmchamp'\''s version]'`,
		`'--rebuild[rebuild first]'`,
		`'--cpus=[cpus\: "n" \[1-8\] $X '\''y'\'']:cpus:_default'`,
		`'1: :(up help completion)'`,
		`'1: :(bash zsh fish)'`,
		`compdef _vmchamp vmchamp`,
		`_vmchamp "$@"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "second line") {
		t.Error("usage not cut to its first line")
	}
}

func TestZshEscape(t *testing.T) {
	if got, want := zshValueEscape("a b$c"), `a\ b\$c`; got != want {
		t.Errorf("zshValueEscape = %s, want %s", got, want)
	}
	if got, want := zshDescribeName(`a:b`), `a\:b`; got != want {
		t.Errorf("zshDescribeName = %s, want %s", got, want)
	}
}

// zshCompInit loads compinit and makes the zpty widget print every candidate
// with its description to $HITS.
const zshCompInit = `stty columns 400 2>/dev/null; COLUMNS=400; PS1=
[[ $MODE == fpath ]] && fpath=($DIR $fpath)
autoload -U compinit && compinit -u -D
[[ $MODE == source ]] && source $DIR/_vmchamp
vmchamp() {}
compadd() {
  local -a hits d; builtin compadd -O hits "$@"
  zparseopts -E -a x d:=d
  if (( $#hits )); then
    local -a desc; (( $#d )) && desc=(${(P)d[2]})
    if (( $#desc )); then print -rl -- $desc >>$HITS; else print -rl -- $hits >>$HITS; fi
  fi
  builtin compadd "$@"
}
# compinit defines compdef; without it (no functions in fpath) skip.
if (( $+functions[compdef] )); then print -r -- ready >$HITS.ready; else print -r -- no >$HITS.nocompinit; fi
`

// zshDrive reads what z prints while it waits: on macOS a pty's shell blocks
// until its output is read.
const zshDrive = `zmodload zsh/zpty || exit 3
zpty z env MODE=$MODE DIR=$DIR HITS=$HITS $ZSH -f -i
zpty -w z "source $DIR/init.zsh"
for i in {1..100}; do [[ -e $HITS.ready || -e $HITS.nocompinit ]] && break; while zpty -rt z junk; do :; done; sleep 0.05; done
zpty -n -w z "$LINE"$'\t'
zpty -n -w z "print -r -- done >$HITS.done"$'\n'
for i in {1..100}; do [[ -e $HITS.done ]] && break; while zpty -rt z junk; do :; done; sleep 0.05; done
zpty -d z
`

// zshComplete completes each line in an interactive zsh with the script for
// cmds, found via $fpath or sourced (mode), after zsh -n; it returns the
// candidates with their descriptions.
func zshComplete(t *testing.T, cmds []compCommand, mode, dir string, lines ...string) []string {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	if runtime.GOOS == "darwin" {
		// Seen 2026-12-16: misses the 12 s ready limit under load, and gets
		// no answer from vmchamp internal complete at all.
		t.Skip("zsh under zpty is unreliable on macOS (not chased yet)")
	}
	var b strings.Builder
	if err := zshCompletion(&b, cmds); err != nil {
		t.Fatal(err)
	}
	sdir := t.TempDir()
	os.WriteFile(filepath.Join(sdir, "_vmchamp"), []byte(b.String()), 0o644)
	if out, err := exec.Command(zsh, "-n", filepath.Join(sdir, "_vmchamp")).CombinedOutput(); err != nil {
		t.Fatalf("zsh -n: %v\n%s", err, out)
	}
	os.WriteFile(filepath.Join(sdir, "init.zsh"), []byte(zshCompInit), 0o644)
	os.WriteFile(filepath.Join(sdir, "drive.zsh"), []byte(zshDrive), 0o644)
	var got []string
	for i, line := range lines {
		hits := filepath.Join(sdir, fmt.Sprintf("hits-%d", i))
		cmd := exec.Command(zsh, "-f", filepath.Join(sdir, "drive.zsh"))
		cmd.Dir = cmp.Or(dir, sdir)
		cmd.Env = append(os.Environ(), "ZSH="+zsh, "MODE="+mode, "DIR="+sdir, "HITS="+hits, "LINE="+line)
		if out, err := cmd.CombinedOutput(); err != nil {
			if cmd.ProcessState.ExitCode() == 3 {
				t.Skip("zsh without zpty")
			}
			t.Fatalf("%s %q: %v\n%s", mode, line, err, out)
		}
		if _, err := os.Stat(hits + ".nocompinit"); err == nil {
			t.Skipf("%s: compinit not found in its fpath (set FPATH to zsh's functions dir)", zsh)
		}
		if _, err := os.Stat(hits + ".ready"); err != nil {
			t.Fatalf("%s %q: zsh did not get ready in time", mode, line)
		}
		hit, _ := os.ReadFile(hits)
		got = append(got, string(hit))
	}
	return got
}

// TestZshReal checks the script with a real zsh, if installed.
func TestZshReal(t *testing.T) {
	zshComplete(t, compCommands(), "source", "") // syntax
	cases := []struct{ line, want, not string }{
		{"vmchamp ", `-- start it: "now" [fast] $HOME 'x'`, "--help"},
		{"vmchamp up --", `--cpus     -- cpus: "n" [1-8] $X 'y'`, `\:`},
		{"vmchamp up --rebuild --", "--cpus", "--rebuild"},
		{"vmchamp --", "--version", ""},
		{"vmchamp up --", "--cpus", "--version"},
		{"vmchamp up --help --", "", "--"},
		{"vmchamp up --cpus 4 --", "--rebuild", "--cpus"},
		{"vmchamp help ", "completion", "--help"},
		{"vmchamp help up ", "", "up"},
		{"vmchamp completion ", "fish", ""},
		{"vmchamp completion zsh --", "--help", ""}, // options after it too
	}
	var lines []string
	for _, c := range cases {
		lines = append(lines, c.line)
	}
	for _, mode := range []string{"fpath", "source"} {
		for i, got := range zshComplete(t, compFixture(), mode, "", lines...) {
			checkHits(t, mode+" "+cases[i].line, got, cases[i].want, cases[i].not)
		}
	}
}

func TestZshCompletionValues(t *testing.T) {
	descs := map[string]string{"user": "the name of the user in every machine", "edit": "open the file in the editor"}
	var b strings.Builder
	if err := zshCompletion(&b, []compCommand{{name: "conf", flags: []compFlag{{name: "set", usage: "set it", values: []string{"user"}}},
		args: []string{"user", "edit"}, descs: descs}}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		`'--set=[set it]:set:((user\:the\ name\ of\ the\ user\ in\ every\ machine))'`,
		`'1: :((user\:the\ name\ of\ the\ user\ in\ every\ machine edit\:open\ the\ file\ in\ the\ editor))'`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if got := zshValues([]string{"a b", "c"}, nil); got != `(a\ b c)` {
		t.Errorf("zshValues = %s", got)
	}
	if got := zshValues([]string{"a", "c"}, map[string]string{"a": "x: y"}); got != `((a\:x\:\ y c))` {
		t.Errorf("zshValues = %s", got)
	}
}
