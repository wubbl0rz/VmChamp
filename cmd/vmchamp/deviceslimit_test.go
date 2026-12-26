package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// An attached device whose audio does not work says so, also once the
// host shows no interfaces of it any more.
func TestDeviceLimit(t *testing.T) {
	old := devicesLimit
	t.Cleanup(func() { devicesLimit = old })
	devicesLimit = func(d usb.Device) string {
		if d.Class == "audio" {
			return "audio does not work"
		}
		return ""
	}
	seen := map[string]string{}
	devs := []usb.Device{{Port: "02100000", Vendor: 0x17a0, Product: 0x0310, Class: "audio"}}
	keepClasses(seen, devs)
	devs[0].Class = ""
	keepClasses(seen, devs)
	ms := usb.Pick([]usb.Spec{devs[0].Spec()}, devs)
	if sts := deviceStates(ms, ms, engine.USBSync{}, nil); sts[0].State != "attached · audio does not work" {
		t.Fatalf("%q", sts[0].State)
	}
	// Another device at that place is another device.
	other := []usb.Device{{Port: "02100000", Vendor: 1, Product: 2}}
	if keepClasses(seen, other); other[0].Class != "" {
		t.Fatalf("class %q", other[0].Class)
	}
}
