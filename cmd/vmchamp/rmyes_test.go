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

// F6: rm --yes (-y) removes without asking, also without a terminal,
// where rm alone refuses; never with --all or --leftovers.
func TestRmYes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("rmyes")
	saveAs(t, p)
	path, _ := p.SettingsFile()
	// confirmRm: the answer yes, the home too.
	task := ui.NewTask("x", time.Now())
	home, _ := p.HomeDir()
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, dir, err := confirmRm(context.Background(), task, p, &engine.Machine{State: "running"}, true); !ok || dir != home || err != nil {
		t.Errorf("confirmRm yes: %v, %q, %v", ok, dir, err)
	}
	task.Stop()

	// Without a terminal (stdin not one): refused, nothing removed.
	_, errOut, code := runMain(t, "rm", "rmyes")
	if code == 0 || !strings.Contains(errOut, "run rm in a terminal to confirm, or rm --yes") {
		t.Errorf("rm without a terminal: %d %q", code, errOut)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("rm without --yes removed the settings: %v", err)
	}
	for _, flag := range []string{"--yes", "-y"} {
		saveAs(t, p)
		if out, errOut, code := runMain(t, "rm", flag, "rmyes"); code != 0 {
			t.Errorf("rm %s: %d %q %q", flag, code, out, errOut)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("rm %s kept the settings: %v", flag, err)
		}
	}
	// Not with --all or --leftovers (their semantics stay).
	for _, other := range []string{"--all", "--leftovers"} {
		if _, errOut, code := runMain(t, "rm", "--yes", other); code != 2 || !strings.Contains(errOut, "--yes is not for --all or --leftovers") {
			t.Errorf("rm --yes %s: %d %q", other, code, errOut)
		}
	}
}
