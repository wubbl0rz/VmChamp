package guest

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeScreen sets up a machine with a screen: the unit file, a card, an X
// socket path (made when listen), and a systemctl that records its calls.
func fakeScreen(t *testing.T, active string) *[]string {
	dir := t.TempDir()
	unit := filepath.Join(dir, "unit")
	os.WriteFile(unit, nil, 0o644)
	oldUnit, oldCards, oldX, oldCtl, oldReady := screenUnitFile, screenCards, screenXSocket, screenSystemctl, screenReady
	t.Cleanup(func() {
		screenUnitFile, screenCards, screenXSocket, screenSystemctl, screenReady = oldUnit, oldCards, oldX, oldCtl, oldReady
	})
	ready := filepath.Join(dir, "ready")
	screenReady = func() string { return ready }
	screenUnitFile = unit
	screenCards = func() []string { return []string{"/dev/dri/card0"} }
	screenXSocket = filepath.Join(dir, "X20")
	var calls []string
	screenSystemctl = func(args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "is-active":
			return active + "\n", nil
		case "start":
			l, err := net.Listen("unix", screenXSocket)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Close() })
			os.WriteFile(ready, nil, 0o600)
			active = "active"
		case "stop":
			active = "inactive"
		}
		return "", nil
	}
	return &calls
}

func TestOnScreen(t *testing.T) {
	fakeScreen(t, "inactive")
	if !onScreen() {
		t.Error("unit and card: not on the screen")
	}
	screenCards = func() []string { return nil }
	if onScreen() {
		t.Error("no card (a container, a Linux vm): on the screen")
	}
	screenCards = func() []string { return []string{"/dev/dri/card0"} }
	screenUnitFile = filepath.Join(t.TempDir(), "none")
	if onScreen() {
		t.Error("no unit (not a vm): on the screen")
	}
}

func TestScreenDesktop(t *testing.T) {
	if _, err := exec.LookPath("Xorg"); err != nil {
		// start checks for Xorg first; a stub in PATH.
		bin := t.TempDir()
		os.WriteFile(filepath.Join(bin, "Xorg"), []byte("#!/bin/sh\n"), 0o755)
		t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	unit := ScreenUnit(u.Username)
	calls := fakeScreen(t, "inactive")
	var out strings.Builder
	if err := screenDesktop(&out, "status"); !errors.Is(err, ErrDesktopStopped) {
		t.Errorf("status of a stopped desktop: %v", err)
	}
	out.Reset()
	if err := screenDesktop(&out, "start"); err != nil || !strings.Contains(out.String(), "started on the machine's screen") {
		t.Fatalf("start: %v %q", err, out.String())
	}
	if !slices.Contains(*calls, "start "+unit) {
		t.Errorf("calls %q", *calls)
	}
	out.Reset()
	if err := screenDesktop(&out, "start"); err != nil || !strings.Contains(out.String(), "running") {
		t.Errorf("start again: %v %q", err, out.String())
	}
	if n := strings.Count(strings.Join(*calls, "\n"), "start "+unit); n != 1 {
		t.Errorf("started %d times", n)
	}
	if err := screenDesktop(&out, "socket"); err == nil {
		t.Error("a VNC socket on the screen")
	}
	out.Reset()
	if err := screenDesktop(&out, "stop"); err != nil || out.String() != "desktop: stopped\n" || !slices.Contains(*calls, "stop "+unit) {
		t.Errorf("stop: %v %q %q", err, out.String(), *calls)
	}
}
