package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

func TestDevicesRow(t *testing.T) {
	ant := usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009, Serial: "A1", Name: "ANT USB-m Stick"}
	key := usb.Device{Bus: 1, Addr: 6, Port: "1-3", Vendor: 0x1050, Product: 0x0407, Name: "YubiKey"}
	h := Host{USB: []usb.Device{ant, key}, USBUsable: map[string]bool{"1-2": true}}
	s := &Settings{Backend: engine.BackendVM, Devices: "dead:beef"}
	r := devicesRow(s, h)
	if !r.Find || r.Locked() != "" {
		t.Fatalf("row: find %v, locked %q", r.Find, r.Locked())
	}
	labels := func(rows []ui.Row) []string {
		var ls []string
		for _, x := range rows {
			ls = append(ls, x.Label+x.Heading)
		}
		return ls
	}
	if got := strings.Join(labels(r.Sub), "|"); got != "ANT USB-m Stick|YubiKey|not plugged in|dead:beef" {
		t.Fatalf("sub rows %q", got)
	}
	r.Sub[0].Move(0)
	if s.Devices != "dead:beef,0fcf:1009:A1" {
		t.Errorf("on: %q (with its serial)", s.Devices)
	}
	if n := r.Sub[1].Note(); !strings.Contains(n, "no access") {
		t.Errorf("the key's note: %q", n)
	}
	r.Sub[3].Move(0)
	r.Sub[0].Move(0)
	if s.Devices != "" {
		t.Errorf("off: %q", s.Devices)
	}
	// A rootless engine cannot: locked unless the settings name some.
	c := &Settings{Backend: engine.BackendContainer}
	hr := h
	hr.EngineCaps = engine.EngineCaps{Podman: true, Rootless: true}
	if why := devicesRow(c, hr).Locked(); !strings.Contains(why, "rootless") {
		t.Errorf("rootless: %q", why)
	}
	if why := devicesRow(c, h).Locked(); why != "" {
		t.Errorf("rootful: %q", why)
	}
}

func TestDeviceRules(t *testing.T) {
	ant := usb.Device{Bus: 1, Addr: 5, Port: "1-2", Vendor: 0x0fcf, Product: 0x1009, Serial: "A1"}
	key := usb.Device{Bus: 1, Addr: 6, Port: "1-3", Vendor: 0x1050, Product: 0x0407}
	h := Host{USB: []usb.Device{ant, key}, USBUsable: map[string]bool{"1-2": true}}
	s := &Settings{Devices: "0fcf:1009,1050:0407"}
	rs := DeviceRules(s, h, "max")
	if len(rs) != 1 || !strings.Contains(rs[0], `ATTR{idVendor}=="1050"`) {
		t.Errorf("rules %q: only the key's, the stick is the user's already", rs)
	}
}

func TestDevicesSetting(t *testing.T) {
	var s Settings
	if err := s.set(Host{}, "devices", "0FCF:1009, 0403:6010:FT1"); err != nil {
		t.Fatal(err)
	}
	if s.Devices != "0fcf:1009,0403:6010:FT1" {
		t.Errorf("%q", s.Devices)
	}
	if err := s.set(Host{}, "devices", "nonsense"); err == nil {
		t.Error("want an error")
	}
	if vm := s.VM(); vm["usb"] != "true" {
		t.Errorf("VM %v: usb", vm)
	}
	if vm := (&Settings{}).VM(); vm["usb"] != "" {
		t.Errorf("no devices: %v", vm)
	}
}
