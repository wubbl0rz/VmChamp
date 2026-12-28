package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolMissing(t *testing.T) {
	const claude, codex = "https://code.claude.com/docs/en/setup", "https://github.com/openai/codex"
	for _, c := range []struct {
		cmd, features, page, example string
	}{
		{"claude", "build mise nix", claude, "mise use -g claude-code@latest"},
		{"claude", "nix", claude, "devbox global add claude-code"},
		{"claude", "", claude, ""},
		{"codex", "mise", codex, "mise use -g codex@latest"},
		{"codex", "nix", codex, "devbox global add codex"},
		{"codex", "build", codex, ""},
	} {
		if what, page, example := ToolMissing(c.cmd, strings.Fields(c.features)); page != c.page || example != c.example || !strings.Contains(what, "yourself") {
			t.Errorf("%s with %q: %q, %q, %q", c.cmd, c.features, what, page, example)
		}
	}
	if what, page, example := ToolMissing("ssh", nil); what+page+example != "" {
		t.Errorf("ssh: %q %q %q", what, page, example)
	}
}

// Typed and not there, claude and codex get the hint that fits the
// machine, after what an earlier handler says; one that ran the command
// itself (mise installs a tool its config names) gets none, nor does any
// other command.
func TestNotFound(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	const miseHandle = "command_not_found_handle() { echo \"bash: command not found: $1\" >&2; return 127; }\n"
	run := func(earlier, cmd string, programs ...string) (string, int) {
		t.Helper()
		dir := t.TempDir()
		for _, p := range programs {
			if err := os.WriteFile(filepath.Join(dir, p), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		script := earlier + notFoundScript([]string{"claude", "ssh"}) + "PATH=" + dir + "\n" + cmd + "\n"
		c := exec.Command("bash", "--norc", "--noprofile", "-c", script)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	hint := "hint: vmchamp hands over only the login, install Claude Code in the machine yourself\n  https://code.claude.com/docs/en/setup\n"
	for _, c := range []struct {
		name, earlier, cmd string
		programs           []string
		want               string
		rc                 int
	}{
		{"mise", miseHandle, "claude --x", []string{"mise", "devbox"}, "bash: command not found: claude\n" + hint + "  for example: mise use -g claude-code@latest\n", 127},
		{"nix", "", "claude", []string{"devbox"}, "bash: claude: command not found\n" + hint + "  for example: devbox global add claude-code\n", 127},
		{"neither", "", "claude", nil, "bash: claude: command not found\n" + hint, 127},
		{"codex, not in the setting auth", "", "codex", []string{"mise"}, "bash: codex: command not found\n", 127},
		{"another command", miseHandle, "nope", []string{"mise"}, "bash: command not found: nope\n", 127},
		{"another command, no handler", "", "nope", nil, "bash: nope: command not found\n", 127},
		{"the earlier handler ran it", "command_not_found_handle() { echo ran \"$@\"; return 3; }\n", "claude a 'b c'", nil, "ran claude a b c\n", 3},
		{"there", "", "claude", []string{"claude"}, "", 0},
	} {
		if out, rc := run(c.earlier, c.cmd, c.programs...); out != c.want || rc != c.rc {
			t.Errorf("%s: exit %d\n%s\nwant %d\n%s", c.name, rc, out, c.rc, c.want)
		}
	}
	m := Machine{User: "u", PubKey: "k"}
	if !strings.Contains(Setup(m), "\nrm -f "+notFoundFile+"\n") {
		t.Error("no login: Setup does not remove it")
	}
	m.Logins = []string{"claude"}
	if !strings.Contains(Setup(m), "\n"+notFoundSetup(m.Logins)+"\n") {
		t.Error("Setup does not write it")
	}
}
