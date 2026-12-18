package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// status's devices line: a line per device, its state as an aside (it
// was one line of "Title (state) · Title (state (…))", long and nested).
func TestDevicesLine(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	p := project.At(t.TempDir())
	s := &settings.Settings{Devices: "0fcf:1009,1050:0407"}
	sts := []deviceState{
		{Spec: "0fcf:1009", Title: "ANT Stick", State: "attached"},
		{Spec: "1050:0407", Title: "Ledger Nano", State: "not attached: no access"},
	}
	b, _ := json.Marshal(sts)
	file, err := p.DevicesFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := devicesLine(p, s, true), "ANT Stick · attached\nLedger Nano · not attached: no access"; got != want {
		t.Errorf("running:\n%q\nwant\n%q", got, want)
	}
	if got := devicesLine(p, s, false); strings.Count(got, "\n") != 1 || strings.Contains(got, "attached") {
		t.Errorf("stopped: %q", got)
	}
}

// A machine's text in a device's state (an error with what guest usbip
// printed) reaches the terminal with no escape sequence: neither from a
// sync nor from a devices file written before it was cleaned.
func TestDevicesStateClean(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	p := project.At(t.TempDir())
	const osc = "\x1b]52;c;QQ==\x07"
	d := usb.Device{Vendor: 0x0fcf, Product: 0x1009, Bus: 1, Addr: 2, Name: "ANT" + osc}
	sp, err := usb.ParseSpec("0fcf:1009")
	if err != nil {
		t.Fatal(err)
	}
	m := usb.Match{Spec: sp, Device: &d, Count: 1}
	for _, st := range append(deviceStates([]usb.Match{m}, []usb.Match{m}, engine.USBSync{}, errors.New("in the machine: "+osc)),
		deviceStates([]usb.Match{m}, []usb.Match{m}, engine.USBSync{Failed: map[string]error{d.Node(): errors.New(osc)}}, nil)...) {
		if strings.ContainsAny(st.Title+st.State, "\x1b\x07") {
			t.Errorf("state %q", st)
		}
	}
	b, _ := json.Marshal([]deviceState{{Spec: "0fcf:1009", Title: "ANT" + osc, State: "not attached: " + osc}})
	file, err := p.DevicesFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := devicesLine(p, &settings.Settings{Devices: "0fcf:1009"}, true); strings.ContainsAny(got, "\x1b\x07") || !strings.Contains(got, "not attached") {
		t.Errorf("status: %q", got)
	}
}
