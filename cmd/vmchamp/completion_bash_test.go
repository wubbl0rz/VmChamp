package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

// bashScript writes the script for bashFixture to a file and returns its path.
func bashScript(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	var b strings.Builder
	if err := bashCompletion(&b, bashFixture); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "vmchamp.bash")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBashCompletionSyntax(t *testing.T) {
	path := bashScript(t)
	if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", `source "$1" && complete -p vmchamp`, "_", path).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "-F _vmchamp") {
		t.Fatalf("complete -p: %v\n%s", err, out)
	}
}

func TestBashCompletion(t *testing.T) {
	path := bashScript(t)
	const driver = `source "$1" || exit 1
shift
COMP_WORDS=("$@")
COMP_CWORD=$((${#COMP_WORDS[@]} - 1))
COMP_LINE="${COMP_WORDS[*]}"
COMP_POINT=${#COMP_LINE}
_vmchamp
echo "${COMPREPLY[*]}"`
	for _, tc := range []struct{ line, want string }{
		{"", "up clean build help completion"},
		{"cl", "clean"},
		{"c", "clean completion"},
		{"clean --", "--all --home --prune --help"},
		{"clean --p", "--prune"},
		{"clean ", "--all --home --prune --help"},
		{"clean --all --", "--home --prune --help"},
		{"clean --all --a", ""},
		{"clean --prune --all ", "--home --help"},
		{"clean --help --", "--all --home --prune --help"},
		{"up -", "--help"},
		{"-", "--help --version"},
		{"--v", "--version"},
		{"clean --v", ""},
		{"help ", "up clean build help completion"},
		{"help c", "clean completion"},
		{"help --", "--help"},
		{"help clean ", ""},
		{"completion ", "bash fish zsh"},
		{"completion z", "zsh"},
		{"completion bash ", ""},
		{"build --engine ", ""},
		{"build --engine --", ""},
		{"build --engine = ", ""},
		{"build --engine podman --", "--fresh --help"},
		{"build --engine = podman --", "--fresh --help"},
		{"build --fresh --", "--engine --help"},
		{"nope --", ""},
	} {
		words := append([]string{"vmchamp"}, strings.Split(tc.line, " ")...)
		args := append([]string{"--norc", "--noprofile", "-c", driver, "_", path}, words...)
		out, err := exec.Command("bash", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", tc.line, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.line, got, tc.want)
		}
	}
}

// A target positional: the machine names vmchamp ls gives (a fake
// vmchamp, not on PATH: the scripts run compExe), directories only for
// a word that looks like a path or that no name fits; scratch only the
// names.
func TestBashCompletionTarget(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	fixture := []compCommand{
		{name: "up", flags: []compFlag{{name: "rebuild", boolean: true}}, target: true, names: machineNames},
		{name: "scratch", names: scratchNames},
		{name: "rm", target: true, names: machineNames, multi: true},
	}
	dir, bin := t.TempDir(), filepath.Join(t.TempDir(), "it's built")
	os.Mkdir(filepath.Join(dir, "proj"), 0o755)
	os.Mkdir(filepath.Join(dir, "app"), 0o755) // as a machine is called
	os.WriteFile(filepath.Join(dir, "plain"), nil, 0o644)
	os.Mkdir(bin, 0o755)
	old := compExe
	compExe = filepath.Join(bin, "vmchamp")
	t.Cleanup(func() { compExe = old })
	var b strings.Builder
	if err := bashCompletion(&b, fixture); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(compExe, []byte("#!/bin/sh\ncase \"$*\" in\n'internal complete scratch') printf 'tmp\\n' ;;\n'internal complete machines') printf 'app\\ntmp\\n' ;;\nesac\n"), 0o755)
	cmd := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
COMP_WORDS=(vmchamp up "") COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp up a) COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp up --rebuild t) COMP_CWORD=3; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp up p) COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp up ./) COMP_CWORD=2; _vmchamp; printf '%s\n' "${COMPREPLY[@]}" | sort | paste -sd " "
COMP_WORDS=(vmchamp scratch "") COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp scratch p) COMP_CWORD=2; _vmchamp; echo "[${COMPREPLY[*]}]"
COMP_WORDS=(vmchamp up proj "") COMP_CWORD=3; _vmchamp; echo "[${COMPREPLY[*]}]"
COMP_WORDS=(vmchamp up --) COMP_CWORD=2; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp rm app "") COMP_CWORD=3; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp rm app ./p) COMP_CWORD=3; _vmchamp; echo "${COMPREPLY[*]}"`)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := string(out), "app tmp\napp\ntmp\nproj\n./app ./proj\ntmp\n[]\n[]\n--rebuild --help\napp tmp\n./proj\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Positional args after an option with a value: the value is no positional.
func TestBashCompletionArgsAfterValue(t *testing.T) {
	fixture := []compCommand{{name: "x", flags: []compFlag{{name: "v"}}, args: []string{"a", "b"}}}
	var b strings.Builder
	if err := bashCompletion(&b, fixture); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c",
		b.String()+`
COMP_WORDS=(vmchamp x --v 1 "") COMP_CWORD=4; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp x --v = 1 "") COMP_CWORD=5; _vmchamp; echo "${COMPREPLY[*]}"
COMP_WORDS=(vmchamp x a "") COMP_CWORD=3; _vmchamp; echo "[${COMPREPLY[*]}]"`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := string(out), "a b\na b\n[]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Fixed values of an option (--set <key>), described; the first
// positional, also after an option with its value.
func TestBashCompletionValues(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	descs := map[string]string{"user": "the name of the user in every machine", "edit": "open the file in the editor"}
	fixture := []compCommand{{name: "conf", flags: []compFlag{{name: "set", values: []string{"user"}}, {name: "v"}},
		args: []string{"user", "edit"}, descs: descs}}
	var b strings.Builder
	if err := bashCompletion(&b, fixture); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
t() { COMP_WORDS=(vmchamp "$@"); COMP_CWORD=$((${#COMP_WORDS[@]} - 1)); _vmchamp; echo "[${COMPREPLY[*]}]"; }
t conf ""
t conf u
t conf user ""
t conf --set ""
t conf --set u
t conf --set =
t conf --set = u
t conf --v ""
t conf --v 1 ""
t conf --`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	described := "[user  (the name of the user in every machine) edit  (open the file in the editor)]"
	want := described + "\n[user]\n[]\n[user]\n[user]\n[user]\n[user]\n[]\n" + described + "\n[--set --v --help]\n"
	if string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

// An option's values that vmchamp gives (features new --from).
func TestBashCompletionValueNames(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	exe := filepath.Join(t.TempDir(), "vmchamp")
	os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$*\" = 'internal complete features' ] && printf 'docker\\tDocker\\nbuild\\tC\\n'\n"), 0o755)
	old := compExe
	compExe = exe
	t.Cleanup(func() { compExe = old })
	fixture := []compCommand{{name: "features", flags: []compFlag{{name: "from", valueNames: featureNames}}, args: []string{"new"}}}
	var b strings.Builder
	if err := bashCompletion(&b, fixture); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
t() { COMP_WORDS=(vmchamp "$@"); COMP_CWORD=$((${#COMP_WORDS[@]} - 1)); _vmchamp; echo "[${COMPREPLY[*]}]"; }
t features new x --from d
t features new x --from = b`).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := string(out), "[docker]\n[build]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
