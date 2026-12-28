package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// auth add names the way to install a tool that the running machine lacks,
// by its features; nothing for one that is there.
func TestToolMissingHints(t *testing.T) {
	old := toolMissing
	t.Cleanup(func() { toolMissing = old })
	toolMissing = func(_ context.Context, _ *project.Project, tool string) bool { return tool == "claude" }
	var b strings.Builder
	s := &settings.Settings{Features: "mise"}
	toolMissingHints(context.Background(), &b, project.Scratch("api"), s, []string{"claude", "codex", "ssh"})
	const hint = "hint: vmchamp hands over only the login, install Claude Code in the machine yourself\n  https://code.claude.com/docs/en/setup\n"
	if got := plainText(b.String()); got != hint+"  for example: mise use -g claude-code@latest\n" {
		t.Errorf("mise: %q", got)
	}
	b.Reset()
	s.Features = ""
	toolMissingHints(context.Background(), &b, project.Scratch("api"), s, []string{"claude"})
	if got := plainText(b.String()); got != hint {
		t.Errorf("neither mise nor nix: %q", got)
	}
}

// The script finds a tool on the PATH and in mise's shims of the home the
// user database names, and exits toolMissingCode without it.
func TestToolThereScript(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(bin, "getent"), "echo u:x:1:1::"+home+":/bin/sh\n")
	run := func(tool string) int {
		c := exec.Command("sh", "-c", toolThereScript, "sh", tool)
		c.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
		c.Run()
		return c.ProcessState.ExitCode()
	}
	if got := run("vmchamp-no-such-tool"); got != toolMissingCode {
		t.Errorf("missing: exit %d", got)
	}
	put(filepath.Join(home, claudeShims, "vmchamp-no-such-tool"), "")
	if got := run("vmchamp-no-such-tool"); got != 0 {
		t.Errorf("a shim of mise: exit %d", got)
	}
}

// A machine had a login when it is noted before the start's bridge hands
// it on; one just made had none, whatever a machine of its name left.
func TestHadLogins(t *testing.T) {
	codexTest(t)
	p := project.Scratch("api")
	if had := hadLogins(p, false); had[claudeNotes] || had[codexNotes] {
		t.Errorf("no note: %v", had)
	}
	if err := claudeNotes.markSave(p.VM(), claudeauth.Stamp{ID: "a"}, false); err != nil {
		t.Fatal(err)
	}
	if had := hadLogins(p, false); !had[claudeNotes] || had[codexNotes] {
		t.Errorf("a login of Claude Code: %v", had)
	}
	if had := hadLogins(p, true); had[claudeNotes] {
		t.Errorf("a new machine: %v", had)
	}
}
