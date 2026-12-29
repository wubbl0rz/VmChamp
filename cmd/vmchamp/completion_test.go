package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/testguard"
)

// TestMain runs main instead of the tests when runMain asks for it.
// errSudoInTest is what sudo gives in tests: none runs.
var errSudoInTest = errors.New("tests run no sudo")

func TestMain(m *testing.M) {
	engine.SwapQEMU()
	// No test writes a system file (sudo may need no password here).
	writeSystemFile = func(context.Context, string, string) error { return errors.New("tests write no system file") }
	readSystemFile = func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	runSudoWrite = func(context.Context, string, string) error { return errSudoInTest }
	runSudoSteps = func(context.Context, []helperStep) error { return errSudoInTest }
	if path := os.Getenv("VMCHAMP_TEST_BRIDGE_HOLD"); path != "" {
		holdBridgeLock(path, os.Getenv("VMCHAMP_TEST_BRIDGE_READY") == "1")
	}
	if path := os.Getenv(signalsEnv); path != "" {
		awaitSignal(path)
	}
	// netd's keeper runs its caged half without this test's environment.
	if os.Getenv("VMCHAMP_TEST_MAIN") == "1" || len(os.Args) > 2 && os.Args[1] == "internal" && confined[os.Args[2]] {
		if os.Getenv(fakeSectionsEnv) == "1" {
			fakeSections()
		}
		os.Args = append([]string{"vmchamp"}, os.Args[1:]...)
		main()
		os.Exit(0)
	}
	// The guard notes the dirs the run started with; then never touch the
	// user's real runtime dir (engine.userBase) nor cache dir: vmchamp run
	// by runMain makes the cache dir (on a Mac a build log of project app
	// landed in ~/Library/Caches/vmchamp, 2026-12-16).
	guard := testguard.New(testguard.UserDirs())
	tmp, err := os.MkdirTemp("", "vmchamp-cmd-test-")
	if err != nil {
		panic(err)
	}
	if os.Getenv(engine.TestUserRunEnv) == "" {
		os.Setenv(engine.TestUserRunEnv, tmp+"/run")
	}
	if os.Getenv("VMCHAMP_DIR") == "" {
		os.Setenv("XDG_CACHE_HOME", tmp+"/cache")
	}
	code := guard.Run(m, os.Stderr)
	os.RemoveAll(tmp)
	os.RemoveAll(cloneTemplate.dir)
	os.Exit(code)
}

func runMain(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1")
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), code
}

func findComp(t *testing.T, cmds []compCommand, name string) compCommand {
	t.Helper()
	i := slices.IndexFunc(cmds, func(c compCommand) bool { return c.name == name })
	if i < 0 {
		t.Fatalf("no command %q in compCommands", name)
	}
	return cmds[i]
}

func flagNames(c compCommand) []string {
	var names []string
	for _, f := range c.flags {
		names = append(names, f.name)
	}
	return names
}

func TestCompCommands(t *testing.T) {
	cmds := compCommands()
	var names []string
	for _, c := range cmds {
		if c.hidden {
			continue // fork: not offered (TestInternalHidden), only its words
		}
		names = append(names, c.name)
		if c.summary == "" {
			t.Errorf("%s has no summary", c.name)
		}
		for _, f := range c.flags {
			if f.name == "help" || f.name == "h" {
				t.Errorf("%s lists --%s: the generators add it", c.name, f.name)
			}
			if f.usage == "" || strings.Contains(f.usage, "\n") {
				t.Errorf("%s --%s: usage %q is not one line", c.name, f.name, f.usage)
			}
		}
	}
	var want []string
	for _, d := range docs {
		want = append(want, d.name)
	}
	want = append(want, "list", "ps") // the aliases, sorted, after the docs
	if !slices.Equal(names, want) {
		t.Errorf("commands %q, want %q", names, want)
	}
	// An alias completes as its command.
	for _, a := range []string{"ps", "list"} {
		if c := findComp(t, cmds, a); !slices.Equal(flagNames(c), flagNames(findComp(t, cmds, "ls"))) {
			t.Errorf("%s has flags %+v, want those of ls", a, c.flags)
		}
	}
	if c := findComp(t, cmds, "filter"); c.dynamic != "internal complete filter" || len(c.args) > 0 {
		t.Errorf("filter dynamic %q, args %q; want internal complete filter, no args", c.dynamic, c.args)
	}
	// The machine goes with -m, completed by vmchamp; scratch's only
	// names scratch machines, rm takes several. Dynamic commands
	// complete -m themselves (machineComplete).
	for _, c := range cmds {
		if c.dynamic != "" {
			continue
		}
		var got compFlag
		for _, f := range c.flags {
			if f.name == "machine" {
				got = f
			}
		}
		want := compFlag{}
		name := c.name
		if a, ok := aliases[name]; ok {
			name = a
		}
		if machineCommands[name] {
			want = compFlag{machine: machineNames, multi: c.name == "rm" || c.name == "logs"}
			if c.name == "scratch" {
				want.machine = scratchNames
			}
		}
		if got.machine != want.machine || got.multi != want.multi {
			t.Errorf("%s: --machine completes by %q (multi %v), want %q (%v)", c.name, got.machine, got.multi, want.machine, want.multi)
		}
	}

	if got := findComp(t, cmds, "completion").args; !slices.Equal(got, []string{"bash", "fish", "zsh"}) {
		t.Errorf("completion args %q, want bash fish zsh", got)
	}
	// help takes only --guide: no commands after it.
	if c := findComp(t, cmds, "help"); !slices.Equal(flagNames(c), []string{"guide"}) || c.args != nil || c.dynamic != "" {
		t.Errorf("help completes flags %q, args %q, dynamic %q; want only --guide", flagNames(c), c.args, c.dynamic)
	}
}

// The words of a dynamic completion: -m and its value are the machine,
// not positionals; names given with -m are not offered again, only whole
// ones (s-1 does not hide s-10).
func TestMachineWords(t *testing.T) {
	for _, c := range []struct {
		words, rest, given []string
	}{
		{[]string{""}, []string{""}, nil},
		{[]string{"add", "-m", "app", "tok", ""}, []string{"add", "tok", ""}, []string{"app"}},
		{[]string{"--machine", "s-1", "-m", "s"}, []string{"s"}, []string{"s-1"}},
		{[]string{"--machine=a", "x", "--yes", ""}, []string{"x", "--yes", ""}, []string{"a"}},
		{[]string{"-m"}, []string{"-m"}, nil},
	} {
		rest, given := machineWords(c.words)
		if !slices.Equal(rest, c.rest) || !slices.Equal(given, c.given) {
			t.Errorf("machineWords %q = %q, %q; want %q, %q", c.words, rest, given, c.rest, c.given)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"--machine=ap", "ap"}, {"-m=./x", "./x"}, {"app", "app"}, {"--machinex", "--machinex"},
	} {
		if got := machineValueWord(c.in); got != c.want {
			t.Errorf("machineValueWord %q = %q, want %q", c.in, got, c.want)
		}
	}
	for _, w := range []string{"./a", "~/src", "a/b", ".x"} {
		if !looksLikePath(w) {
			t.Errorf("%q looks like no path", w)
		}
	}
	if looksLikePath("app") {
		t.Errorf("app looks like a path")
	}
}

// The scripts complete -m's value by vmchamp, given the typed words.
// Checks the script text; the shells run them in TestBashCompletion,
// TestPathCompletionReal and TestCompletionDescribed where installed.
func TestCompletionMachineValue(t *testing.T) {
	cmds := []compCommand{
		{name: "rm", summary: "remove", flags: []compFlag{{name: "machine", machine: machineNames, multi: true}}},
		{name: "scratch", summary: "start", flags: []compFlag{{name: "machine", machine: scratchNames}}},
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		var b strings.Builder
		if err := compShells[sh](&b, cmds); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		for _, n := range []string{machineNames, scratchNames} {
			if !strings.Contains(out, n) {
				t.Errorf("%s: -m not completed by %s:\n%s", sh, n, out)
			}
		}
	}
}

func TestCompletionErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"completion"}, "error: name a shell: bash, fish or zsh"},
		{[]string{"completion", "tcsh"}, `error: unknown shell "tcsh": bash, fish or zsh`},
		{[]string{"completion", "bash", "zsh"}, `error: unexpected arguments ["zsh"]`},
		{[]string{"completion", "--x", "bash"}, "error: unknown option --x"},
		{[]string{"completion", "--path", "vmchamp", "bash"}, `error: --path "vmchamp" is not absolute`},
		{[]string{"completion", "--install", "--path", "/usr/bin/vmchamp", "bash"}, "error: --path only when printing a script"},
	} {
		stdout, stderr, code := runMain(t, tc.args...)
		if code != 2 || !strings.Contains(stderr, tc.want) || stdout != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout %q; want 2 and %q", tc.args, code, stderr, stdout, tc.want)
		}
		if !strings.Contains(stderr, "vmchamp completion --help") {
			t.Errorf("%q: stderr %q does not point at the help page", tc.args, stderr)
		}
	}
}

func TestCompletionHelp(t *testing.T) {
	for _, args := range [][]string{{"completion", "--help"}, {"completion", "bash", "-h"}} {
		stdout, stderr, code := runMain(t, args...)
		if code != 0 || stderr != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr)
		}
		wants := []string{
			"vmchamp completion --install [SHELL]\n",
			"vmchamp completion --uninstall [SHELL]\n",
			"vmchamp completion SHELL\n",
			"  vmchamp completion --install\n",
			"  source <(vmchamp completion bash)\n",
		}
		for _, want := range wants {
			if !strings.Contains(stdout, want) {
				t.Errorf("%q: help lacks %q:\n%s", args, want, stdout)
			}
		}
		if strings.Contains(stdout, "Values with a meaning") {
			t.Errorf("%q: help has the values:\n%s", args, stdout)
		}
	}
}

func TestCompletionScripts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		_, stderr, code := runMain(t, "completion", shell)
		if code != 0 || stderr != "" {
			t.Errorf("completion %s: exit %d, stderr %q", shell, code, stderr)
		}
	}
}

// TestCompletionPath: completion --path makes the scripts run that vmchamp
// (a package's /usr/bin/vmchamp), not the one that printed them.
func TestCompletionPath(t *testing.T) {
	const path = "/opt/pkg/vmchamp"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		with, stderr, code := runMain(t, "completion", "--path", path, shell)
		if code != 0 || stderr != "" {
			t.Fatalf("completion --path %s: exit %d, stderr %q", shell, code, stderr)
		}
		if !strings.Contains(with, path) {
			t.Errorf("completion --path %s: the script does not run %s:\n%s", shell, path, with)
		}
		if strings.Contains(with, exe) {
			t.Errorf("completion --path %s: the script still names %s", shell, exe)
		}
		without, _, _ := runMain(t, "completion", shell)
		if strings.Contains(without, path) {
			t.Errorf("completion %s names %s without --path", shell, path)
		}
	}
}
