package main

import (
	"bufio"
	"context"
	"io/fs"
	"strings"
	"testing"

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
}

// The rule is written only after a yes, only to vmchamp's file; a
// device no project picks any more is taken back, the file goes once
// it holds nothing.
func TestGiveDevices(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	ant := usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009, Serial: "A1", Name: "ANT"}
	h := settings.Host{USB: []usb.Device{ant}, USBUsable: map[string]bool{}}
	s := &settings.Settings{Devices: "0fcf:1009:A1"}
	var cur *settings.Settings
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
	if err := giveDevices(context.Background(), cur, s, h, false); err != nil || wrote != nil {
		t.Fatalf("KEY=VALUE wrote %v (%v)", wrote, err)
	}
	answer("n")
	if err := giveDevices(context.Background(), cur, s, h, true); err != nil || wrote != nil {
		t.Fatalf("no: wrote %v (%v)", wrote, err)
	}
	answer("y")
	if err := giveDevices(context.Background(), cur, s, h, true); err != nil || len(wrote) != 1 || wrote[0] != usb.RuleFile {
		t.Fatalf("yes: wrote %v (%v)", wrote, err)
	}
	if !strings.Contains(file, usb.SpecRule(ant.Spec(), hostUserName())) {
		t.Errorf("no rule:\n%s", file)
	}
	// Yours now: nothing to do, nothing asked.
	h.USBUsable["1-2"] = true
	answer("y")
	if err := giveDevices(context.Background(), cur, s, h, true); err != nil || len(wrote) != 1 {
		t.Fatalf("again: wrote %v (%v)", wrote, err)
	}
	// Another project's setup, which never named it: nothing taken back.
	other := &settings.Settings{Devices: "1050:0407"}
	answer("y")
	if err := giveDevices(context.Background(), other, other, h, true); err != nil || len(wrote) != 1 {
		t.Fatalf("other project: wrote %v (%v)", wrote, err)
	}
	// Unpicked: taken back, and the file goes.
	cur = &settings.Settings{Devices: s.Devices}
	s.Devices = ""
	answer("y")
	if err := giveDevices(context.Background(), cur, s, h, true); err != nil || len(wrote) != 2 || file != "" {
		t.Fatalf("take back: wrote %v, file %q (%v)", wrote, file, err)
	}
}
