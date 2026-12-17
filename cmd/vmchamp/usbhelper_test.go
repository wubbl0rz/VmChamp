package main

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func TestHelperSteps(t *testing.T) {
	steps := helperInstallSteps("/c/vmchamp-usbd", 501)
	if len(steps) != 4 || !steps[0].Optional || steps[1].Args[len(steps[1].Args)-1] != usb.HelperBin ||
		steps[2].Args[len(steps[2].Args)-1] != usb.HelperPlist || !strings.Contains(steps[2].Stdin, "<string>501</string>") {
		t.Fatalf("install steps: %+v", steps)
	}
	for _, s := range append(steps, helperRemoveSteps()...) {
		for _, a := range s.Args {
			// Only vmchamp's own files and launchd's job of it.
			if strings.HasPrefix(a, "/") && a != usb.HelperBin && a != usb.HelperPlist && a != "/c/vmchamp-usbd" && a != "/dev/stdin" {
				t.Errorf("step touches %s", a)
			}
		}
	}
	p := helperPlist(501)
	for _, want := range []string{usb.HelperLabel, usb.HelperBin, usb.HelperSocket, "<integer>438</integer>", "<string>usbd</string>"} {
		if !strings.Contains(p, want) {
			t.Errorf("plist lacks %s", want)
		}
	}
	h := helperHelp(steps)
	if !strings.Contains(h, "sudo launchctl bootout system/vmchamp.usbd 2>/dev/null") || !strings.Contains(h, "<<'EOF'") {
		t.Errorf("help:\n%s", h)
	}
}

// TestMain keeps sudo out of every test.
func TestHelperNoSudo(t *testing.T) {
	if err := runSudoSteps(context.Background(), helperRemoveSteps()); !errors.Is(err, errSudoInTest) {
		t.Fatalf("sudo in a test: %v", err)
	}
}

// addHelper: KEY=VALUE prints the commands; a question runs sudo only
// after a yes (here: the test's refusal), a no changes nothing.
func TestAddHelper(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	old := helperSource
	helperSource = func() (string, error) { return "/c/vmchamp-usbd", nil }
	t.Cleanup(func() { helperSource = old })
	h := settings.Host{USB: []usb.Device{antDevice}, USBUsable: map[string]bool{}}
	s := &settings.Settings{Name: "app", Devices: "0fcf:1009:A1"}
	no := func() bool { return false }
	answer := func(a string) { stdin = bufio.NewReader(strings.NewReader(a + "\n")) }

	out := ui.Plain(stdoutOf(t, func() error { return addHelper(context.Background(), s, h, false, no) }))
	if !strings.Contains(out, "vmchamp setup asks to install it, or run this:") || !strings.Contains(out, "sudo install -o root -g wheel -m 0755 /c/vmchamp-usbd "+usb.HelperBin) {
		t.Fatalf("KEY=VALUE:\n%s", out)
	}
	answer("n")
	out = ui.Plain(stdoutOf(t, func() error { return addHelper(context.Background(), s, h, true, no) }))
	if !strings.Contains(out, "let sudo install it") || !strings.Contains(out, "nothing changed") {
		t.Fatalf("no:\n%s", out)
	}
	answer("y")
	err := addHelper(context.Background(), s, h, true, no)
	if !errors.Is(err, errSudoInTest) {
		t.Fatalf("yes: %v", err)
	}
	// Nothing to do without a device that needs it.
	h.USBUsable = map[string]bool{antDevice.Port: true}
	if err := addHelper(context.Background(), s, h, true, no); err != nil {
		t.Fatalf("usable: %v", err)
	}
}
