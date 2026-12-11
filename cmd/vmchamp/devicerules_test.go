package main

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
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

// The rule is written only after a yes, only to vmchamp's file; a
// device no project picks any more is taken back, the file goes once
// it holds nothing.
func TestGiveDevices(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	ant := usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009, Serial: "A1", Name: "ANT"}
	h := settings.Host{USB: []usb.Device{ant}, USBUsable: map[string]bool{}}
	s := &settings.Settings{Devices: "0fcf:1009:A1"}
	oldIn, oldRead, oldWrite := stdin, readSystemFile, writeSystemFile
	t.Cleanup(func() { readSystemFile, writeSystemFile, stdin = oldRead, oldWrite, oldIn })
	file := ""
	readSystemFile = func(string) ([]byte, error) {
		if file == "" {
			return nil, fs.ErrNotExist
		}
		return []byte(file), nil
	}
	var wrote []string
	writeSystemFile = func(_ context.Context, path, content string) error {
		wrote = append(wrote, path)
		file = content
		return nil
	}
	answer := func(a string) { stdin = bufio.NewReader(strings.NewReader(a + "\n")) }

	// KEY=VALUE: never asks, never writes.
	answer("y")
	if err := giveDevices(context.Background(), s, h, false); err != nil || wrote != nil {
		t.Fatalf("KEY=VALUE wrote %v (%v)", wrote, err)
	}
	answer("n")
	if err := giveDevices(context.Background(), s, h, true); err != nil || wrote != nil {
		t.Fatalf("no: wrote %v (%v)", wrote, err)
	}
	answer("y")
	if err := giveDevices(context.Background(), s, h, true); err != nil || len(wrote) != 1 || wrote[0] != usb.RuleFile {
		t.Fatalf("yes: wrote %v (%v)", wrote, err)
	}
	if !strings.Contains(file, usb.SpecRule(ant.Spec(), hostUserName())) {
		t.Errorf("no rule:\n%s", file)
	}
	// Yours now: nothing to do, nothing asked.
	h.USBUsable["1-2"] = true
	answer("y")
	if err := giveDevices(context.Background(), s, h, true); err != nil || len(wrote) != 1 {
		t.Fatalf("again: wrote %v (%v)", wrote, err)
	}
	// Another project's setup, which never named it: nothing taken back
	// while a saved project picks it.
	save := func(st *settings.Settings) {
		t.Helper()
		dir, err := project.SettingsDir()
		if err == nil {
			err = os.MkdirAll(dir, 0o700)
		}
		if err == nil {
			err = (&settings.Settings{Backend: engine.BackendVM, Devices: st.Devices}).Save(filepath.Join(dir, "ant-1"+project.SettingsExt), "/p/ant")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	save(s)
	other := &settings.Settings{Devices: "1050:0407"}
	answer("y")
	if err := giveDevices(context.Background(), other, h, true); err != nil || len(wrote) != 1 {
		t.Fatalf("other project: wrote %v (%v)", wrote, err)
	}
	// Unpicked: taken back, and the file goes.
	s.Devices = ""
	save(s)
	answer("y")
	out := stdoutOf(t, func() error { return giveDevices(context.Background(), s, h, true) })
	if len(wrote) != 2 || file != "" || !strings.Contains(out, "took back ") {
		t.Fatalf("take back: wrote %v, file %q, %q", wrote, file, out)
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

// A rule entry no saved project names any more (its project went with
// rm): rm only prints the commands, the next setup of any project asks
// to take it back.
func TestGiveDevicesOrphan(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	oldIn, oldRead, oldWrite := stdin, readSystemFile, writeSystemFile
	t.Cleanup(func() { readSystemFile, writeSystemFile, stdin = oldRead, oldWrite, oldIn })
	sp := usb.Spec{Vendor: 0x0fcf, Product: 0x1009, Serial: "A1"}
	orphan := usb.SpecRule(sp, hostUserName())
	file, _, _, _ := usb.UpdateRules("", hostUserName(), []usb.Spec{sp}, nil)
	readSystemFile = func(string) ([]byte, error) { return []byte(file), nil }
	var wrote []string
	writeSystemFile = func(_ context.Context, path, content string) error {
		wrote = append(wrote, path)
		file = content
		return nil
	}
	rmDevices(context.Background(), &settings.Settings{Devices: "0fcf:1009:A1"})
	if wrote != nil {
		t.Fatalf("rm wrote %v", wrote)
	}
	stdin = bufio.NewReader(strings.NewReader("y\n"))
	other := &settings.Settings{Devices: "1050:0407"}
	h := settings.Host{USBUsable: map[string]bool{}}
	if err := giveDevices(context.Background(), other, h, true); err != nil || len(wrote) != 1 || strings.Contains(file, orphan) {
		t.Fatalf("orphan: wrote %v, file %q (%v)", wrote, file, err)
	}
}
