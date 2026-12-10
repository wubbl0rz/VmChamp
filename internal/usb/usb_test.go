package usb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSys makes a sysfs-like tree of devices: name → attributes.
func fakeSys(t *testing.T, devs map[string]map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, attrs := range devs {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for k, v := range attrs {
			if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func dev(bus, addr, vid, pid, serial, product string) map[string]string {
	m := map[string]string{"busnum": bus, "devnum": addr, "idVendor": vid, "idProduct": pid, "bDeviceClass": "00", "product": product}
	if serial != "" {
		m["serial"] = serial
	}
	return m
}

func TestScan(t *testing.T) {
	root := fakeSys(t, map[string]map[string]string{
		"usb1":      dev("1", "1", "1d6b", "0002", "", "root hub"),
		"1-1":       {"busnum": "1", "devnum": "2", "idVendor": "05e3", "idProduct": "0608", "bDeviceClass": "09"},
		"1-1.2":     dev("1", "5", "0fcf", "1009", "", "ANT USB-m Stick"),
		"1-1.2:1.0": {"bInterfaceClass": "ff"},
		"2-3":       dev("2", "7", "0403", "6010", "FT1234", "Dual RS232-HS\x1b[31m"),
		"2-3:1.0":   {"bInterfaceClass": "ff"},
		"2-4":       dev("2", "9", "1050", "0407", "bad serial!", "YubiKey"),
	})
	devs, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 3 {
		t.Fatalf("want 3 devices (no hubs, no root hub, no interfaces), got %+v", devs)
	}
	ant := devs[0]
	if ant.Node() != "/dev/bus/usb/001/005" || ant.ID() != "0fcf:1009" || ant.Port != "1-1.2" || ant.Class != "vendor" {
		t.Errorf("ant: %+v %s", ant, ant.Node())
	}
	if devs[1].Name != "Dual RS232-HS?[31m" {
		t.Errorf("control characters of the device's strings must go: %q", devs[1].Name)
	}
	if devs[2].Serial != "" {
		t.Errorf("a serial a Spec cannot hold is left out: %q", devs[2].Serial)
	}
	if _, err := Scan(filepath.Join(root, "nope")); err != ErrNoUSB {
		t.Errorf("no sysfs: %v", err)
	}
}

func TestParseList(t *testing.T) {
	ss, err := ParseList("0fcf:1009, 0403:6010:FT1234 0fcf:1009")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatList(ss); got != "0fcf:1009,0403:6010:FT1234" {
		t.Errorf("got %q", got)
	}
	for _, bad := range []string{"0fcf", "fcf:1009", "0fcf:10090", "zzzz:1009", "0fcf:1009:a b", "0fcf:1009:a\"b", "0fcf:1009:" + strings.Repeat("a", 65)} {
		if _, err := ParseList(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if ss, err := ParseList("none"); err != nil || ss != nil {
		t.Errorf("none: %v %v", ss, err)
	}
}

// A device the entries do not name is never picked; two that match an
// entry without a serial: none of them.
func TestPick(t *testing.T) {
	devs := []Device{
		{Bus: 1, Addr: 5, Port: "1-1", Vendor: 0x0fcf, Product: 0x1009},
		{Bus: 1, Addr: 6, Port: "1-2", Vendor: 0x0403, Product: 0x6010, Serial: "A"},
		{Bus: 1, Addr: 7, Port: "1-3", Vendor: 0x0403, Product: 0x6010, Serial: "B"},
		{Bus: 2, Addr: 2, Port: "2-1", Vendor: 0x1050, Product: 0x0407, Serial: "KEY"},
	}
	specs, _ := ParseList("0fcf:1009,0403:6010,0403:6010:B,dead:beef")
	ms := Pick(specs, devs)
	if ms[0].Device == nil || ms[0].Device.Port != "1-1" {
		t.Errorf("ant: %+v", ms[0])
	}
	if ms[1].Device != nil || ms[1].Count != 2 || !strings.Contains(ms[1].Why(), "serial") {
		t.Errorf("two FTDIs without a serial must pick none: %+v %q", ms[1], ms[1].Why())
	}
	if ms[2].Device == nil || ms[2].Device.Serial != "B" {
		t.Errorf("by serial: %+v", ms[2])
	}
	if ms[3].Device != nil || ms[3].Why() != "not plugged in" {
		t.Errorf("absent: %+v", ms[3])
	}
	for _, m := range ms {
		if m.Device != nil && m.Device.Vendor == 0x1050 {
			t.Errorf("the key was not named but picked: %+v", m)
		}
	}
	// The same device by two entries: once.
	ms = Pick([]Spec{{Vendor: 0x0fcf, Product: 0x1009}, {Vendor: 0x0fcf, Product: 0x1009, Serial: ""}}, devs)
	if ms[0].Device == nil || ms[1].Device != nil {
		t.Errorf("twice: %+v", ms)
	}
}

func TestUdevRule(t *testing.T) {
	d := Device{Vendor: 0x0403, Product: 0x6010, Serial: "FT1234"}
	r := UdevRule(d, "max")
	for _, want := range []string{`ATTR{idVendor}=="0403"`, `ATTR{idProduct}=="6010"`, `ATTR{serial}=="FT1234"`, `OWNER="max"`, `TAG+="uaccess"`} {
		if !strings.Contains(r, want) {
			t.Errorf("%s: no %s", r, want)
		}
	}
	if strings.Contains(r, "GROUP") {
		t.Errorf("by the user, not a group: %s", r)
	}
	if r := UdevRule(d, `x", RUN+="/bin/sh`); strings.Contains(r, "RUN") || strings.Contains(r, "OWNER") {
		t.Errorf("an odd user name must not go into the rule: %s", r)
	}
}
