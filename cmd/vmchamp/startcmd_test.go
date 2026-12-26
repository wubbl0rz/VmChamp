package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The words of start -- COMMAND reach the command as they are, through
// both shells (sshd's, then the login shell): spaces, quotes, $, globs,
// empty words, newlines and backslashes.
func TestSessionCommandWords(t *testing.T) {
	words := []string{"a b", "it's", `"dq"`, "$HOME", "*", "", `back\slash`, "new\nline", "-n", "; touch pwned", "`id`", "$(id)", "~"}
	argv := append([]string{"printf", "[%s]\n"}, words...)
	for _, sh := range []string{"/bin/sh", "/bin/bash"} {
		if _, err := os.Stat(sh); err != nil {
			continue
		}
		dir := t.TempDir()
		cmd := exec.Command(sh, "-c", sessionCommand(true, argv))
		cmd.Dir = dir
		cmd.Env = []string{"SHELL=" + sh, "HOME=" + dir, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", sh, err)
		}
		var want strings.Builder
		for _, w := range words {
			want.WriteString("[" + w + "]\n")
		}
		if string(out) != want.String() {
			t.Errorf("%s: got\n%s\nwant\n%s", sh, out, want.String())
		}
		if ents, _ := os.ReadDir(dir); len(ents) > 0 {
			t.Errorf("%s: the words ran: %v", sh, ents)
		}
	}
}

// The shell of a session and a command: in /work (a scratch machine: the
// home), the login shell; the command's exit code is the shell's.
func TestSessionCommand(t *testing.T) {
	if got, want := sessionCommand(false, nil), "cd "+plan.WorkDir+` 2>/dev/null; exec "$SHELL" -l`; got != want {
		t.Errorf("session: %q, want %q", got, want)
	}
	if got := sessionCommand(true, nil); got != `exec "$SHELL" -l` {
		t.Errorf("scratch session: %q", got)
	}
	if got, want := sessionCommand(false, []string{"make", "test"}), "cd "+plan.WorkDir+` 2>/dev/null; exec "$SHELL" -lc ''\''make'\'' '\''test'\'''`; got != want {
		t.Errorf("command: %q, want %q", got, want)
	}
	cmd := exec.Command("/bin/sh", "-c", sessionCommand(true, []string{"sh", "-c", "exit 7"}))
	cmd.Env = []string{"SHELL=/bin/sh", "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
		t.Errorf("exit code: %v", err)
	}
}

// A command gets no terminal unless --tty (then always: no terminal here
// changes nothing); the session gets one.
func TestSSHTTY(t *testing.T) {
	for _, c := range []struct {
		run  []string
		tty  bool
		want string
	}{{nil, false, "-t"}, {[]string{"make"}, false, "-T"}, {[]string{"vim"}, true, "-tt"}} {
		if got := sshTTY(c.run, c.tty); got != c.want {
			t.Errorf("%q tty=%v: %s, want %s", c.run, c.tty, got, c.want)
		}
	}
	argv, _ := sshArgs("/c", "app", "-T", "exec sh", "", nil)
	if want := []string{"ssh", "-F", "/c", "-T", "app", "exec sh"}; !slices.Equal(argv, want) {
		t.Errorf("argv %q, want %q", argv, want)
	}
}

func TestSplitRun(t *testing.T) {
	defer func() { runArgv, runMode = nil, false }()
	for _, c := range []struct {
		args, rest, run []string
	}{
		{[]string{"-m", "x"}, []string{"-m", "x"}, nil},
		{[]string{"-m", "x", "--"}, []string{"-m", "x"}, []string{}},
		{[]string{"a=b", "--", "ls", "--", "-l"}, []string{"a=b"}, []string{"ls", "--", "-l"}},
		{[]string{"--", "--help"}, []string{}, []string{"--help"}},
	} {
		rest := splitRun(c.args)
		if !slices.Equal(rest, c.rest) || !slices.Equal(runArgv, c.run) || (runArgv == nil) != (c.run == nil) || runMode != (c.run != nil) {
			t.Errorf("%q: %q %q %v", c.args, rest, runArgv, runMode)
		}
	}
	if got := beforeDash([]string{"-m", "x", "--", "ls", "--help"}); !slices.Equal(got, []string{"-m", "x"}) {
		t.Errorf("beforeDash: %q", got)
	}
	runMode = false
	if failCode(1) != 1 || failCode(2) != 2 {
		t.Error("failCode without a command")
	}
	runMode = true
	if failCode(1) != ownExit || failCode(2) != ownExit {
		t.Error("failCode with a command")
	}
}

// start -- COMMAND needs no terminal and runs the command in the session;
// what start itself prints goes to stderr, so stdout is the command's.
func TestStartRun(t *testing.T) {
	e := fakeProject(t) // no terminal
	var runs [][]string
	old := sessionExec
	sessionExec = func(conf, alias string, scratch bool, run []string) error {
		runs = append(runs, run)
		return nil
	}
	t.Cleanup(func() { sessionExec = old })
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "exited" })

	stdout := os.Stdout
	out := e.run(t, start, "-m", e.p.Dir, "--", "make", "a b", "")
	if len(runs) != 1 || !slices.Equal(runs[0], []string{"make", "a b", ""}) {
		t.Fatalf("runs %q", runs)
	}
	if out != "" {
		t.Errorf("start printed to stdout:\n%s", out)
	}
	if os.Stdout != stdout {
		t.Error("os.Stdout not restored")
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || !m.Running() {
		t.Errorf("not started: %+v", m)
	}
	// -d changes nothing for a command: it runs, then vmchamp ends.
	if e.run(t, start, "-d", "-m", e.p.Dir, "--", "true"); len(runs) != 2 || !slices.Equal(runs[1], []string{"true"}) {
		t.Fatalf("with -d: runs %q", runs)
	}
	// Plain start still wants a terminal or --detach.
	if err := start(e.ctx, []string{"-m", e.p.Dir}); err == nil || !strings.Contains(err.Error(), "no terminal for the ssh session") {
		t.Errorf("start without --: %v", err)
	}
	if len(runs) != 2 {
		t.Errorf("runs %q", runs)
	}
}

// --desktop with -- COMMAND: the window opens first, then the command runs.
func TestStartRunDesktop(t *testing.T) {
	e := fakeProject(t)
	b, err := os.ReadFile(e.conf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.conf, append(b, "features = [\"desktop\"]\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAY", ":99")
	oldView, oldOpen, oldExec := desktopViewer, desktopOpen, sessionExec
	t.Cleanup(func() { desktopViewer, desktopOpen, sessionExec = oldView, oldOpen, oldExec })
	desktopViewer = func() (string, bool, error) { return "viewer", true, nil }
	var got []string
	desktopOpen = func(context.Context, string, *project.Project) error {
		got = append(got, "desktop")
		return nil
	}
	sessionExec = func(_, _ string, _ bool, run []string) error {
		got = append(got, strings.Join(run, " "))
		return nil
	}
	if out := e.run(t, start, "-y", "--desktop", "-m", e.p.Dir, "--", "make", "test"); out != "" {
		t.Errorf("start printed to stdout:\n%s", out)
	}
	if !slices.Equal(got, []string{"desktop", "make test"}) {
		t.Errorf("ran %q", got)
	}
}

// What does not go with -- COMMAND fails before anything starts; vmchamp's
// own failures exit 255 then, apart from the command's codes. A --help
// after -- is the command's.
func TestStartRunUsage(t *testing.T) {
	isolatedProject(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+t.TempDir()+"/none.sock")
	dir := t.TempDir()
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"start", "--desktop", "--no-viewer", "-m", dir, "--", "true"}, 255, "--no-viewer and -- COMMAND: give one of them"},
		{[]string{"start", "-m", dir, "--"}, 255, "no command after --"},
		{[]string{"start", "-t", "-d", "-m", dir}, 2, "--tty goes with -- COMMAND"},
		{[]string{"start", "--bogus", "-m", dir, "--", "true"}, 255, "unknown option --bogus"},
		// A new machine without a terminal: its settings need -y or KEY=VALUE.
		{[]string{"scratch", "-m", "toy", "--", "echo", "a b"}, 255, "vmchamp scratch -m toy -y -- echo 'a b', or KEY=VALUE"},
		{[]string{"start", "-m", dir, "--", "ls", "--help"}, 255, "error:"},
	} {
		stdout, stderr, code := runMain(t, c.args...)
		if code != c.code || !strings.Contains(stderr, c.want) || strings.Contains(stdout, "Usage:") {
			t.Errorf("%q: exit %d, want %d with %q\nstdout: %s\nstderr: %s", c.args, code, c.code, c.want, stdout, stderr)
		}
	}
}
