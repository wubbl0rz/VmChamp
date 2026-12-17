package main

import (
	"context"
	"errors"
	"strings"
	"testing"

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
