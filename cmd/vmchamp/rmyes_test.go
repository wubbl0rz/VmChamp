package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// rm --yes (-y) removes without asking, also without a terminal, where rm
// alone refuses naming --yes.
func TestRmYes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("rmyes")
	saveAs(t, p)
	path, _ := p.SettingsFile()
	// confirmRm: yes, and the home goes too.
	task := ui.NewTask("x", time.Now())
	home, _ := p.HomeDir()
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, dir, err := confirmRm(context.Background(), task, p, &engine.Machine{State: "running"}, true); !ok || dir != home || err != nil {
		t.Errorf("confirmRm yes: %v, %q, %v", ok, dir, err)
	}
	task.Stop()

	// No terminal: refused, nothing removed.
	_, errOut, code := runMain(t, "rm", "-m", "rmyes")
	skipNoEngine(t, errOut)
	if code == 0 || !strings.Contains(errOut, "no terminal to answer: ") || !strings.Contains(errOut, "pass --yes") {
		t.Errorf("rm without a terminal: %d %q", code, errOut)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("rm without --yes removed the settings: %v", err)
	}
	for _, flag := range []string{"--yes", "-y"} {
		saveAs(t, p)
		if out, errOut, code := runMain(t, "rm", flag, "-m", "rmyes"); code != 0 {
			t.Errorf("rm %s: %d %q %q", flag, code, out, errOut)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("rm %s kept the settings: %v", flag, err)
		}
	}
}

// skipNoEngine skips a test whose vmchamp needs an engine (or KVM) that
// this host has not, or that does not run, by what it said.
func skipNoEngine(t *testing.T, errOut string) {
	t.Helper()
	if strings.Contains(errOut, "can run no machines") || strings.Contains(errOut, "does not answer") {
		t.Skip(errOut)
	}
}
