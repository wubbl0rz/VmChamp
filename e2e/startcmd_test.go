//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// startCommand: vmchamp start -- COMMAND on the running machine m runs the
// command in /work, its words as given, with stdin passed through, only
// its output on stdout, and its exit code as vmchamp's (255 for
// vmchamp's own failures).
func startCommand(t *testing.T, m *machine) {
	run := func(stdin string, args ...string) (stdout, stderr string, code int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, live.bin, append([]string{"start", "--"}, args...)...)
		cmd.Dir, cmd.Env = m.dir, m.env
		cmd.Stdin = strings.NewReader(stdin)
		cmd.WaitDelay = 10 * time.Second
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		m.record("$ vmchamp start -- " + strings.Join(args, " ") + "\n" + clean(o.String()+e.String()))
		return o.String(), clean(e.String()), exitCode(err)
	}
	if out, errOut, code := run("", "sh", "-c", "exit 7"); code != 7 || out != "" {
		t.Errorf("exit 7: exit %d, stdout %q:\n%s", code, out, indent(errOut))
	}
	if out, errOut, code := run("hi\n", "cat"); code != 0 || out != "hi\n" {
		t.Errorf("stdin: exit %d, stdout %q, want \"hi\\n\":\n%s", code, out, indent(errOut))
	}
	if out, errOut, code := run("", "pwd"); code != 0 || out != "/work\n" {
		t.Errorf("pwd: exit %d, stdout %q:\n%s", code, out, indent(errOut))
	}
	if out, errOut, code := run("", "printf", "[%s]", "a b", "it's", "$HOME", "*", ""); code != 0 || out != "[a b][it's][$HOME][*][]" {
		t.Errorf("words: exit %d, stdout %q:\n%s", code, out, indent(errOut))
	}
	if out, errOut, code := run("", "test", "-t", "0"); code != 1 || out != "" {
		t.Errorf("a terminal without --tty: exit %d, stdout %q:\n%s", code, out, indent(errOut))
	}
	// -d changes nothing for a command: it runs, and its exit code counts.
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.bin, "start", "--detach", "--", "sh", "-c", "echo ran; exit 5")
	cmd.Dir, cmd.Env = m.dir, m.env
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); exitCode(err) != 5 || o.String() != "ran\n" {
		t.Errorf("--detach with --: exit %d, stdout %q, want 5 and \"ran\\n\":\n%s", exitCode(err), o.String(), indent(clean(e.String())))
	}
}
