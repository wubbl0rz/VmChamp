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
		if err := installSystemFile(context.Background(), p, "x"); err == nil || !strings.Contains(err.Error(), "does not belong to vmchamp") {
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

// Dropping a device from a running container machine says that what
// the machine opened already stays usable until it stops (audit2
// USB-12: removing the node does not close an open file).
func TestUnpickNoteContainer(t *testing.T) {
	ctr := &engine.Machine{Backend: engine.BackendContainer}
	vm := &engine.Machine{Backend: engine.BackendVM}
	two := &settings.Settings{Devices: "0fcf:1009:A1 1234:5678"}
	one := &settings.Settings{Devices: "1234:5678"}
	if n := unpickNote(ctr, two, one); !strings.Contains(n, "stays usable there until it stops") {
		t.Errorf("container, dropped: %q", n)
	}
	if n := unpickNote(ctr, one, two); n != "" {
		t.Errorf("container, added: %q", n)
	}
	if n := unpickNote(vm, two, one); n != "" {
		t.Errorf("vm (device_del closes it): %q", n)
	}
}

// The rules file is written 0644 whatever the user's umask (audit2
// USB-14): with tee and umask 077 it was root's alone, vmchamp could not
// read it again and self repair could never take the rules back.
func TestSudoWriteMode0644(t *testing.T) {
	steps := sudoWriteSteps(usb.RuleFile, "x\n")
	if want := []string{"install", "-m", "0644", "/dev/stdin", usb.RuleFile}; !slices.Equal(steps[0], want) {
		t.Errorf("writes with %q, want %q", steps[0], want)
	}
	if rm := sudoWriteSteps(usb.RuleFile, "")[0]; !slices.Equal(rm, []string{"rm", "-f", "--", usb.RuleFile}) {
		t.Errorf("removes with %q", rm)
	}
	if h := usb.RuleHelp("x\n"); !strings.HasPrefix(h, "sudo install -m 0644 /dev/stdin "+usb.RuleFile+" <<'EOF'\n") {
		t.Errorf("printed: %q", h)
	}
}
