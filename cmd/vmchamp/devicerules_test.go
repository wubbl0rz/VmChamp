package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// vmchamp writes no system file but its own.
func TestInstallSystemFileOwnOnly(t *testing.T) {
	for _, p := range []string{"/etc/passwd", "/etc/udev/rules.d/99-other.rules", usb.RuleFile + ".d", "/etc/udev/rules.d/../rules.d/70-vmchamp-usb.rules"} {
		if err := installSystemFile(context.Background(), p, "x"); err == nil || !strings.Contains(err.Error(), "not vmchamp's own") {
			t.Errorf("%s: %v", p, err)
		}
	}
	// Its own goes to sudo, which TestMain stubs: no test runs it.
	if err := installSystemFile(context.Background(), usb.RuleFile, "x"); !errors.Is(err, errSudoInTest) {
		t.Errorf("own file: %v", err)
	}
}

// A container on a rootless engine binds the nodes it was made with at
// each start: one that is no current pick needs a new machine.
func TestUSBNodesNeedRecreate(t *testing.T) {
	old := usbNodesNow
	t.Cleanup(func() { usbNodesNow = old })
	now := []string{"/dev/bus/usb/001/005"}
	usbNodesNow = func([]usb.Spec) []string { return now }
	s := &settings.Settings{Backend: engine.BackendContainer, Devices: "0fcf:1009:A1"}
	m := &engine.Machine{Backend: engine.BackendContainer, Labels: map[string]string{}}
	devices := func() bool {
		why, _ := replaceReasons(m, s, "u", "h", "")
		return slices.ContainsFunc(why, func(w string) bool { return strings.HasPrefix(w, "devices changed") })
	}
	if devices() {
		t.Error("no label: recreate")
	}
	m.Labels[engine.USBNodesLabel] = "/dev/bus/usb/001/005"
	if devices() {
		t.Error("same pick: recreate")
	}
	now = nil // unpicked, or gone
	s.Devices = ""
	if !devices() {
		t.Error("unpicked: no recreate")
	}
	now = []string{"/dev/bus/usb/001/007"} // replugged: another node
	if !devices() {
		t.Error("other node: no recreate")
	}
}
