package tools

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPUViewHostKeys builds gpuview/hostkeys_test.c (the dead keys of the
// host's keymap, for VNC desktops) and runs it on keymaps of libxkbcommon,
// as a Wayland host has them, and on an X server (Xvfb) for each layout.
func TestGPUViewHostKeys(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "hostkeys_test")
	if out, err := exec.Command(cc, "-std=gnu11", "-Wall", "-Wextra", "-Werror", "-o", bin,
		"gpuview/hostkeys_test.c", "gpuview/hostkeys.c", "-ldl").CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	run := func(t *testing.T, env []string, args ...string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 77 {
			t.Skip("no libxkbcommon, keymaps or libX11")
		}
		if err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	t.Run("wayland", func(t *testing.T) { run(t, nil, "wayland") })
	t.Run("x11", func(t *testing.T) {
		for _, p := range []string{"Xvfb", "setxkbmap", "xkbcomp"} {
			if _, err := exec.LookPath(p); err != nil {
				t.Skip("no " + p)
			}
		}
		// Xvfb picks a free display and writes its number to fd 3.
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		x := exec.Command("Xvfb", "-displayfd", "3", "-noreset", "-nolisten", "tcp")
		x.ExtraFiles = []*os.File{w}
		if err := x.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { x.Process.Kill(); x.Wait() })
		w.Close()
		n, err := bufio.NewReader(r).ReadString('\n')
		if err != nil {
			t.Skipf("Xvfb does not start: %v", err)
		}
		env := []string{"DISPLAY=:" + strings.TrimSpace(n)}
		for _, l := range []string{"de", "fr", "es", "us", "us:intl"} {
			layout, variant, _ := strings.Cut(l, ":")
			set := exec.Command("setxkbmap", "-layout", layout, "-variant", variant)
			set.Env = append(os.Environ(), env...)
			if out, err := set.CombinedOutput(); err != nil {
				t.Fatalf("setxkbmap %s: %v\n%s", l, err, out)
			}
			t.Run(l, func(t *testing.T) { run(t, env, "x11", l) })
		}
	})
}
