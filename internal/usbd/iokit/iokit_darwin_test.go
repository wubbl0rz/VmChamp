//go:build darwin && cgo

package iokit

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usbd"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

func TestDevices(t *testing.T) {
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ds, err := b.Devices()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		t.Logf("%08x addr %d %04x:%04x serial %q speed %d hub %t input %t refusal %q",
			d.Location, d.Address, d.Vendor, d.Product, d.Serial, d.Speed, d.Hub, d.Input, d.Refusal())
		if d.Speed < usbip.SpeedLow || d.Speed > usbip.SpeedSuper {
			t.Errorf("%08x: speed %d", d.Location, d.Speed)
		}
	}
}

func TestWatch(t *testing.T) {
	b, _ := New()
	stop, err := b.Watch(func(usbd.Dev) {})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	stop()
}

func TestCaptureMissing(t *testing.T) {
	b, _ := New()
	if _, err := b.Capture(0x7f654321); err == nil {
		t.Fatal("captured a device that is not there")
	} else {
		t.Log(err)
	}
}
