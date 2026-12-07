package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// bashFixture stands in for compCommands.
var bashFixture = []compCommand{
	{name: "up", summary: "start the machine and connect"},
	{name: "clean", summary: "remove images", flags: []compFlag{
		{name: "all", usage: "everything", boolean: true},
		{name: "home", usage: "the home volume", boolean: true},
		{name: "prune", usage: "prune the engine", boolean: true},
	}},
	{name: "build", summary: "rebuild the image", flags: []compFlag{
		{name: "engine", usage: "engine to use"},
		{name: "fresh", usage: "no cache", boolean: true},
	}},
	{name: "help", summary: "show help", args: []string{"up", "clean", "build", "help", "completion"}},
	{name: "completion", summary: "print a completion script", args: []string{"bash", "fish", "zsh"}},
}

// fakeCompExe makes compExe a fake vmchamp (not on PATH, in a dir whose
// name needs quoting) that prints answers[args] for its arguments: the
// scripts generated after it call it for internal complete. Given words
// after machineNames or scratchNames, it leaves out the names among them
// but the last, as vmchamp does (notGiven).
func fakeCompExe(t *testing.T, answers map[string]string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "it's built")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake, given, n := "#!/bin/sh\ncase \"$*\" in\n", "", 0
	for args, out := range answers {
		n++
		f := filepath.Join(dir, fmt.Sprintf("answer%d", n))
		os.WriteFile(f, []byte(out), 0o644)
		fake += shq.Quote(args) + ") cat " + shq.Quote(f) + " ;;\n"
		if args == machineNames || args == scratchNames {
			given += shq.Quote(args+" ") + "*) shift " + fmt.Sprint(len(strings.Fields(args))) + `
	g=; while [ $# -gt 1 ]; do g="$g$1
"; shift; done
	G=$g awk -F '\t' 'BEGIN { n = split(ENVIRON["G"], a, "\n"); for (i = 1; i <= n; i++) if (a[i] != "") g[a[i]] } !($1 in g)' ` +
				shq.Quote(f) + " ;;\n"
		}
	}
	fake += given
	old := compExe
	compExe = filepath.Join(dir, "vmchamp")
	t.Cleanup(func() { compExe = old })
	if err := os.WriteFile(compExe, []byte(fake+"esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// checkHits fails where got (a shell's candidates for line) lacks want
// or has not; "" for neither.
func checkHits(t *testing.T, line, got, want, not string) {
	t.Helper()
	if want != "" && !strings.Contains(got, want) {
		t.Errorf("%q: no %q in:\n%s", line, want, got)
	}
	if not != "" && strings.Contains(got, not) {
		t.Errorf("%q: unwanted %q in:\n%s", line, not, got)
	}
}

// bashScript writes the bash script for cmds to a file and returns its
// path.
func bashScript(t *testing.T, cmds []compCommand) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	var b strings.Builder
	if err := bashCompletion(&b, cmds); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "vmchamp.bash")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// bashComplete completes each line (its words split at spaces, the
// last "" after a space) with the script, in one bash in dir with env
// added, and returns the COMPREPLY of each.
func bashComplete(t *testing.T, script, dir string, env []string, lines ...string) [][]string {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"--norc", "--noprofile", "-c", `source "$1" || exit 1
shift
for line; do
	read -ra COMP_WORDS <<<"$line"; [[ $line == *" " ]] && COMP_WORDS+=("")
	COMP_CWORD=$((${#COMP_WORDS[@]} - 1)) COMP_LINE=$line COMP_POINT=${#line} COMPREPLY=()
	_vmchamp
	((${#COMPREPLY[@]})) && printf '%s\n' "${COMPREPLY[@]}"
	printf '\036\n'
done`, "bash", script}, lines...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v\n%s", lines, err, out)
	}
	replies := strings.Split(string(out), "\036\n")
	if len(replies) != len(lines)+1 {
		t.Fatalf("%q: %d replies:\n%s", lines, len(replies)-1, out)
	}
	got := make([][]string, len(lines))
	for i, r := range replies[:len(lines)] {
		if r != "" {
			got[i] = strings.Split(strings.TrimSuffix(r, "\n"), "\n")
		}
	}
	return got
}

func TestBashCompletionSyntax(t *testing.T) {
	path := bashScript(t, bashFixture)
	if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", `source "$1" && complete -p vmchamp`, "_", path).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "-F _vmchamp") {
		t.Fatalf("complete -p: %v\n%s", err, out)
	}
}

// The candidates of a line (after vmchamp) for a fixture, with what its
// fake vmchamp (compExe) answers, in a dir with the dirs proj and app (as
// a machine is called) and a file:
//   - plain: commands, options (each once, none after --help or as an
//     option's value), positionals;
//   - target: the machine names vmchamp ls gives, directories only for
//     a word that looks like a path or that no name fits; scratch only
//     the names; rm several;
//   - after value: positionals after an option with a value: the value
//     is no positional;
//   - values: fixed values of an option (--set <key>), described; the
//     first positional, also after an option with its value;
//   - value names: an option's values that vmchamp gives (features new
//     --from);
//   - sub names: the second positional after a subcommand (features
//     edit <name>): the names of subNames, then nothing.
func TestBashCompletion(t *testing.T) {
	descs := map[string]string{"user": "the name of the user in every machine", "edit": "open the file in the editor"}
	fixtures := map[string]struct {
		cmds    []compCommand
		answers map[string]string
	}{
		"plain": {bashFixture, nil},
		"target": {[]compCommand{
			{name: "up", flags: []compFlag{{name: "rebuild", boolean: true}}, target: true, names: machineNames},
			{name: "scratch", names: scratchNames},
			{name: "rm", target: true, names: machineNames, multi: true},
		}, map[string]string{scratchNames: "tmp\n", machineNames: "app\ntmp\n"}},
		"after value": {[]compCommand{{name: "x", flags: []compFlag{{name: "v"}}, args: []string{"a", "b"}}}, nil},
		"values": {[]compCommand{{name: "conf", flags: []compFlag{{name: "set", values: []string{"user"}}, {name: "v"}},
			args: []string{"user", "edit"}, descs: descs}}, nil},
		"value names": {[]compCommand{{name: "features", flags: []compFlag{{name: "from", valueNames: featureNames}}, args: []string{"new"}}},
			map[string]string{featureNames: "docker\tDocker\nbuild\tC\n"}},
		// rm takes several names: one given already is not offered
		// again, the others are (also one that another starts with).
		"multi": {[]compCommand{
			{name: "rm", flags: []compFlag{{name: "yes", boolean: true}}, target: true, names: machineNames, multi: true},
			{name: "up", target: true, names: machineNames},
		}, map[string]string{machineNames: "app\ns-1\ns-10\n"}},
		"sub names": {[]compCommand{{name: "features", flags: []compFlag{{name: "vm", boolean: true}}, args: featuresCommands, subNames: featureNames}},
			map[string]string{featureNames: "build\nrg\n"}},
	}
	described := "user  (the name of the user in every machine) edit  (open the file in the editor)"
	cases := []struct{ fixture, line, want string }{
		{"plain", "", "up clean build help completion"},
		{"plain", "cl", "clean"},
		{"plain", "c", "clean completion"},
		{"plain", "clean --", "--all --home --prune --help"},
		{"plain", "clean --p", "--prune"},
		{"plain", "clean ", "--all --home --prune --help"},
		{"plain", "clean --all --", "--home --prune --help"},
		{"plain", "clean --all --a", ""},
		{"plain", "clean --prune --all ", "--home --help"},
		{"plain", "clean --help --", "--all --home --prune --help"},
		{"plain", "up -", "--help"},
		{"plain", "-", "--help --version"},
		{"plain", "--v", "--version"},
		{"plain", "clean --v", ""},
		{"plain", "help ", "up clean build help completion"},
		{"plain", "help c", "clean completion"},
		{"plain", "help --", "--help"},
		{"plain", "help clean ", ""},
		{"plain", "completion ", "bash fish zsh"},
		{"plain", "completion z", "zsh"},
		{"plain", "completion bash ", ""},
		{"plain", "build --engine ", ""},
		{"plain", "build --engine --", ""},
		{"plain", "build --engine = ", ""},
		{"plain", "build --engine podman --", "--fresh --help"},
		{"plain", "build --engine = podman --", "--fresh --help"},
		{"plain", "build --fresh --", "--engine --help"},
		{"plain", "nope --", ""},
		{"target", "up ", "app tmp"},
		{"target", "up a", "app"},
		{"target", "up --rebuild t", "tmp"},
		{"target", "up p", "proj"},
		{"target", "up ./", "./app ./proj"},
		{"target", "scratch ", "tmp"},
		{"target", "scratch p", ""},
		{"target", "up proj ", ""},
		{"target", "up --", "--rebuild --help"},
		{"target", "rm app ", "tmp"},
		{"target", "rm tmp ", "app"},
		{"target", "rm app tmp ", "app proj"}, // no name left: directories
		{"multi", "rm ", "app s-1 s-10"},
		{"multi", "rm s", "s-1 s-10"},
		{"multi", "rm app ", "s-1 s-10"},
		{"multi", "rm s-10 s", "s-1"},
		{"multi", "rm s-1 s", "s-10"},
		{"multi", "rm s-1 --yes s-10 ", "app"},
		{"multi", "rm app s-1 s-", "s-10"},
		{"multi", "rm app s-1 --", "--yes --help"},
		{"multi", "up app ", ""},
		{"target", "rm app ./p", "./proj"},
		{"after value", "x --v 1 ", "a b"},
		{"after value", "x --v = 1 ", "a b"},
		{"after value", "x a ", ""},
		{"values", "conf ", described},
		{"values", "conf u", "user"},
		{"values", "conf user ", ""},
		{"values", "conf --set ", "user"},
		{"values", "conf --set u", "user"},
		{"values", "conf --set =", "user"},
		{"values", "conf --set = u", "user"},
		{"values", "conf --v ", ""},
		{"values", "conf --v 1 ", described},
		{"values", "conf --", "--set --v --help"},
		{"value names", "features new x --from d", "docker"},
		{"value names", "features new x --from = b", "build"},
		{"sub names", "features ", "new edit rm test"},
		{"sub names", "features edit ", "build rg"},
		{"sub names", "features test --vm r", "rg"},
		{"sub names", "features test rg ", ""},
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "proj"), 0o755)
	os.Mkdir(filepath.Join(dir, "app"), 0o755)
	os.WriteFile(filepath.Join(dir, "plain"), nil, 0o644)
	for name, f := range fixtures {
		fakeCompExe(t, f.answers)
		script := bashScript(t, f.cmds)
		var lines []string
		var idx []int
		for i, c := range cases {
			if c.fixture == name {
				lines, idx = append(lines, "vmchamp "+c.line), append(idx, i)
			}
		}
		for j, got := range bashComplete(t, script, dir, nil, lines...) {
			c := cases[idx[j]]
			if strings.HasSuffix(c.line, "/") || allDirs(dir, got) {
				slices.Sort(got) // directories, in the order of the dir
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("%s %q: got %q, want %q", name, c.line, strings.Join(got, " "), c.want)
			}
		}
	}
}

// allDirs reports whether every name in names is a directory in dir:
// bash lists those in the order of the file system.
func allDirs(dir string, names []string) bool {
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(n, "/"))); err != nil || !fi.IsDir() {
			return false
		}
	}
	return len(names) > 0
}
