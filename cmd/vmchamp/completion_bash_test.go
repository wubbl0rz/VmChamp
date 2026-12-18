package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// fakeCompExe makes compExe a fake vmchamp, in a dir needing quoting,
// that prints answers[args]. For -m's value (machineNames, scratchNames)
// it answers as machineValueCands: the names that start with the last
// word and were not given with -m; machineNames a path directive for a
// path-like word or when no name fits.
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
			dirs := map[bool]string{true: "1"}[args == machineNames]
			given += shq.Quote(args+" ") + "*) shift " + fmt.Sprint(len(strings.Fields(args))) + `
	g= prev= cur= i=0
	for a; do
		i=$((i + 1))
		if [ $i -eq $# ]; then cur=${a#--machine=}
		elif [ "$prev" = -m ] || [ "$prev" = --machine ]; then g="$g$a
"
		fi
		prev=$a
	done
	case $cur in */* | .* | '~'*) [ -n "` + dirs + `" ] && { printf '\tdirs\n'; exit; } ;; esac
	out=$(G=$g C=$cur awk -F '\t' 'BEGIN { n = split(ENVIRON["G"], a, "\n"); for (i = 1; i <= n; i++) if (a[i] != "") g[a[i]] } !($1 in g) && index($1, ENVIRON["C"]) == 1' ` +
				shq.Quote(f) + `)
	if [ -n "$out" ]; then printf '%s\n' "$out"; elif [ -n "` + dirs + `" ]; then printf '\tdirs\n'; fi ;;
`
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

// checkHits fails if got lacks want or contains not ("" skips either).
func checkHits(t *testing.T, line, got, want, not string) {
	t.Helper()
	if want != "" && !strings.Contains(got, want) {
		t.Errorf("%q: no %q in:\n%s", line, want, got)
	}
	if not != "" && strings.Contains(got, not) {
		t.Errorf("%q: unwanted %q in:\n%s", line, not, got)
	}
}

// needBash4 skips where bash is older than 4 (macOS's /bin/bash 3.2): the
// script needs local -A and mapfile, as bash-completion does.
func needBash4(t *testing.T) {
	t.Helper()
	out, err := exec.Command("bash", "-c", "echo ${BASH_VERSINFO[0]}").Output()
	if err != nil {
		t.Skipf("no bash: %v", err)
	}
	if v, _ := strconv.Atoi(strings.TrimSpace(string(out))); v < 4 {
		t.Skipf("bash %s: the completion script needs bash 4 or newer", strings.TrimSpace(string(out)))
	}
}

func bashScript(t *testing.T, cmds []compCommand) string {
	t.Helper()
	needBash4(t)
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

// bashComplete runs the script on each line in one bash and returns each COMPREPLY.
func bashComplete(t *testing.T, script, dir string, env []string, lines ...string) [][]string {
	t.Helper()
	needBash4(t)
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

// macOS's bash 3.2 cannot run the script: sourcing it there registers
// nothing and says nothing (bash keeps its own completion).
func TestBashCompletionOld(t *testing.T) {
	out, err := exec.Command("/bin/bash", "-c", "echo $BASH_VERSINFO").Output()
	if err != nil || strings.TrimSpace(string(out)) != "3" {
		t.Skip("no bash 3 at /bin/bash (a Mac has one)")
	}
	var b strings.Builder
	if err := bashCompletion(&b, bashFixture); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "vmchamp.bash")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = exec.Command("/bin/bash", "--norc", "--noprofile", "-c", `source "$1"; echo "rc=$?"; complete -p vmchamp`, "_", path).CombinedOutput()
	if err == nil || !strings.HasPrefix(string(out), "rc=0\n") || strings.Contains(string(out), "-F _vmchamp") {
		t.Errorf("bash 3: %v\n%s", err, out)
	}
}

// Bash candidates per fixture: options once each and none after --help;
// directories only for path-like words or when no machine name fits; an
// option's value is not a positional; fixed values are described.
func TestBashCompletion(t *testing.T) {
	descs := map[string]string{"user": "the name of the user in every machine", "edit": "open the file in the editor"}
	fixtures := map[string]struct {
		cmds    []compCommand
		answers map[string]string
	}{
		"plain": {bashFixture, nil},
		"machine": {[]compCommand{
			{name: "up", flags: []compFlag{{name: "rebuild", boolean: true}, {name: "machine", machine: machineNames}}},
			{name: "scratch", flags: []compFlag{{name: "machine", machine: scratchNames}}},
			{name: "rm", flags: []compFlag{{name: "machine", machine: machineNames, multi: true}}},
		}, map[string]string{scratchNames: "tmp\n", machineNames: "app\ntmp\n"}},
		"after value": {[]compCommand{{name: "x", flags: []compFlag{{name: "v"}}, args: []string{"a", "b"}}}, nil},
		"values": {[]compCommand{{name: "conf", flags: []compFlag{{name: "set", values: []string{"user"}}, {name: "v"}},
			args: []string{"user", "edit"}, descs: descs}}, nil},
		// rm takes several machines: one already given is not offered again.
		"multi": {[]compCommand{
			{name: "rm", flags: []compFlag{{name: "yes", boolean: true}, {name: "machine", machine: machineNames, multi: true}}},
			{name: "up", flags: []compFlag{{name: "machine", machine: machineNames}}},
		}, map[string]string{machineNames: "app\ns-1\ns-10\n"}},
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
		{"machine", "up ", "--rebuild --machine --help"},
		{"machine", "up -m ", "app tmp"},
		{"machine", "up --machine a", "app"},
		{"machine", "up --rebuild -m t", "tmp"},
		{"machine", "up -m p", "proj"}, // no name fits: directories
		{"machine", "up -m ./", "./app ./proj"},
		{"machine", "up --machine = a", "app"},
		{"machine", "up -m app ", "--rebuild --help"},
		{"machine", "up -m app --", "--rebuild --help"},
		{"machine", "up app", ""}, // a positional is no machine
		{"machine", "scratch -m ", "tmp"},
		{"machine", "scratch -m p", ""},
		{"machine", "scratch -m ./", ""},
		{"machine", "rm -m app -m ", "tmp"},
		{"machine", "rm -m tmp -m ", "app"},
		{"machine", "rm -m app -m tmp -m ", "app proj"}, // no name left: directories
		{"machine", "rm -m app -m ./p", "./proj"},
		{"machine", "rm -m app --", "--machine --help"},
		{"multi", "rm -m ", "app s-1 s-10"},
		{"multi", "rm -m s", "s-1 s-10"},
		{"multi", "rm -m app -m ", "s-1 s-10"},
		{"multi", "rm -m s-10 -m s", "s-1"},
		{"multi", "rm -m s-1 -m s", "s-10"},
		{"multi", "rm -m s-1 --yes --machine s-10 -m ", "app"},
		{"multi", "rm -m app -m s-1 -m s-", "s-10"},
		{"multi", "rm -m app -m s-1 --", "--yes --machine --help"},
		{"multi", "up -m app ", "--help"},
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

// allDirs reports whether every name is a directory in dir (bash lists
// those in file system order).
func allDirs(dir string, names []string) bool {
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(n, "/"))); err != nil || !fi.IsDir() {
			return false
		}
	}
	return len(names) > 0
}
