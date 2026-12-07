package main

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// TestMain runs main instead of the tests when runMain asks for it, with
// the arguments after the test binary's own.
func TestMain(m *testing.M) {
	if path := os.Getenv("VMCHAMP_TEST_BRIDGE_HOLD"); path != "" {
		holdBridgeLock(path, os.Getenv("VMCHAMP_TEST_BRIDGE_READY") == "1")
	}
	if path := os.Getenv(signalsEnv); path != "" {
		awaitSignal(path)
	}
	if os.Getenv("VMCHAMP_TEST_MAIN") == "1" {
		if os.Getenv(fakeSectionsEnv) == "1" {
			fakeSections()
		}
		os.Args = append([]string{"vmchamp"}, os.Args[1:]...)
		main()
		os.Exit(0)
	}
	// Never the user's real dir of vmchamp (engine.userBase: the
	// containers' runtime dirs, the ports registry).
	if os.Getenv(engine.TestUserRunEnv) == "" {
		dir, err := os.MkdirTemp("", "vmchamp-user-run-")
		if err != nil {
			panic(err)
		}
		os.Setenv(engine.TestUserRunEnv, dir)
		code := m.Run()
		os.RemoveAll(dir)
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// runMain runs vmchamp with args and returns its stdout, stderr and exit
// code.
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
	want = append(want, "list", "ps", "help") // the aliases, sorted, after the docs
	// An alias completes as its command.
	for _, a := range []string{"ps", "list"} {
		if c := findComp(t, cmds, a); !slices.Equal(flagNames(c), []string{"scratch"}) {
			t.Errorf("%s has flags %+v, want those of ls", a, c.flags)
		}
	}
	if !slices.Equal(names, want) {
		t.Errorf("commands %q, want %q", names, want)
	}

	if got := flagNames(findComp(t, cmds, "rm")); !slices.Equal(got, []string{"all", "force", "leftovers", "yes"}) {
		t.Errorf("rm flags %q, want all force leftovers yes (not -y)", got)
	}
	for _, name := range []string{"start", "scratch"} {
		c := findComp(t, cmds, name)
		if len(c.flags) != 2 || c.flags[0].name != "recreate" || c.flags[1].name != "verbose" || !c.flags[1].boolean || !strings.HasPrefix(c.flags[1].usage, "show the whole output of the build") || strings.Contains(c.flags[1].usage, "\n") {
			t.Errorf("%s flags %+v, want --recreate and --verbose", name, c.flags)
		}
	}
	if got := flagNames(findComp(t, cmds, "status")); !slices.Equal(got, []string{"ssh-config", "verbose"}) {
		t.Errorf("status flags %q, want ssh-config verbose", got)
	}
	all := findComp(t, cmds, "rm").flags[0]
	if !all.boolean || !strings.HasPrefix(all.usage, "remove every project and scratch machine without a machine") {
		t.Errorf("rm --all is %+v", all)
	}
	if c := findComp(t, cmds, "filter"); c.dynamic != "internal complete filter" || len(c.args) > 0 {
		t.Errorf("filter dynamic %q, args %q; want internal complete filter, no args", c.dynamic, c.args)
	}
	if c := findComp(t, cmds, "network"); !slices.Equal(flagNames(c), []string{"for"}) || c.flags[0].boolean ||
		!slices.Equal(c.flags[0].values, []string{"5m", "10m", "30m", "1h"}) || !slices.Equal(c.args, []string{"all", "closed", "filtered", "internet"}) || c.descs["internet"] == "" {
		t.Errorf("network flags %+v, args %q; want --for 5m 10m 30m 1h, all closed filtered internet", c.flags, c.args)
	}
	for _, name := range []string{"setup", "stop", "pull"} {
		if c := findComp(t, cmds, name); len(c.flags) > 0 || len(c.args) > 0 {
			t.Errorf("%s has flags %+v, args %q, want none", name, c.flags, c.args)
		}
	}
	if c := findComp(t, cmds, "ls"); !slices.Equal(flagNames(c), []string{"scratch"}) || len(c.args) > 0 || c.target || c.names != "" {
		t.Errorf("ls has flags %+v, args %q, target %v, names %q", c.flags, c.args, c.target, c.names)
	}
	for _, c := range cmds {
		target := slices.Contains([]string{"start", "status", "logs", "setup", "network", "pull", "rm"}, c.name)
		names := map[bool]string{true: machineNames}[target]
		switch c.name {
		case "scratch":
			names = scratchNames
		case "stop": // only machine names, no dirs
			names = machineNames
		}
		if c.target != target || c.names != names {
			t.Errorf("%s: target %v, names %q; want %v, %q", c.name, c.target, c.names, target, names)
		}
		if multi := c.name == "rm"; c.multi != multi { // rm takes several
			t.Errorf("%s: multi %v, want %v", c.name, c.multi, multi)
		}
	}

	if got := findComp(t, cmds, "completion").args; !slices.Equal(got, []string{"bash", "fish", "zsh"}) {
		t.Errorf("completion args %q, want bash fish zsh", got)
	}
	// help takes the commands, then their subcommands (helpComplete).
	if got := findComp(t, cmds, "help").dynamic; got != "internal complete help" {
		t.Errorf("help completes by %q", got)
	}
}

// vmchamp help <TAB> offers the commands, then after a command its
// subcommands, after filter groups theirs; no topics, nothing hidden.
func TestCompletionHelpWords(t *testing.T) {
	words := func(args ...string) []string {
		out, stderr, code := runMain(t, append([]string{"internal", "complete", "help"}, args...)...)
		if code != 0 || stderr != "" {
			t.Fatalf("%q: exit %d %s", args, code, stderr)
		}
		var ws []string
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if w, _, _ := strings.Cut(l, "\t"); w != "" {
				ws = append(ws, w)
			}
		}
		return ws
	}
	var cmds []string
	for _, d := range docs {
		cmds = append(cmds, d.name)
	}
	if got := words(""); !slices.Equal(got, append(cmds, "list", "ps")) {
		t.Errorf("help: %q", got)
	}
	if got := words("fi"); !slices.Equal(got, []string{"filter"}) {
		t.Errorf("help fi: %q", got)
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"filter", ""}, filterSubOrder},
		{[]string{"filter", "groups", ""}, groupsSubOrder},
		{[]string{"features", ""}, featuresCommands},
		{[]string{"self", "config", ""}, []string{"edit"}},
		{[]string{"self", ""}, selfNames()},
		{[]string{"start", ""}, nil},
		{[]string{"unattended", ""}, nil},
		{[]string{"rules"}, nil},
	} {
		if got := words(tc.args...); !slices.Equal(got, tc.want) {
			t.Errorf("help %q: %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestCompletionErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"completion"}, "error: which shell? One of bash, fish, zsh"},
		{[]string{"completion", "tcsh"}, `error: unknown shell "tcsh", one of bash, fish, zsh`},
		{[]string{"completion", "bash", "zsh"}, `error: unexpected arguments ["zsh"]`},
		{[]string{"completion", "--x", "bash"}, "error: unknown option --x"},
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
	for _, args := range [][]string{{"completion", "--help"}, {"completion", "bash", "-h"}, {"help", "completion"}} {
		stdout, stderr, code := runMain(t, args...)
		if code != 0 || stderr != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr)
		}
		// Each shell's line, and where it goes; not the internals.
		wants := []string{
			"vmchamp completion <shell>",
			"  source <(vmchamp completion bash)\n",
			"  source <(vmchamp completion zsh)\n",
			"  vmchamp completion fish | source\n",
			"~/.bashrc", "~/.zshrc", "after compinit", "~/.config/fish/config.fish",
		}
		for _, want := range wants {
			if !strings.Contains(stdout, want) {
				t.Errorf("%q: help lacks %q:\n%s", args, want, stdout)
			}
		}
		for _, not := range []string{"fpath", "Values with a meaning"} {
			if strings.Contains(stdout, not) {
				t.Errorf("%q: help has %q:\n%s", args, not, stdout)
			}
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
