package iokit

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

func TestSpeedOf(t *testing.T) {
	for _, c := range []struct {
		dev, usb int
		want     uint32
	}{
		{0, -1, usbip.SpeedLow}, {1, -1, usbip.SpeedFull}, {2, 3, usbip.SpeedHigh},
		{3, -1, usbip.SpeedSuper}, {4, 5, usbip.SpeedSuper},
		{-1, 1, usbip.SpeedFull}, {-1, 2, usbip.SpeedLow}, {-1, 3, usbip.SpeedHigh},
		{-1, 4, usbip.SpeedSuper}, {-1, -1, usbip.SpeedFull},
	} {
		if got := speedOf(c.dev, c.usb); got != c.want {
			t.Errorf("speedOf(%d, %d) = %d, want %d", c.dev, c.usb, got, c.want)
		}
	}
}

func TestCleanSerial(t *testing.T) {
	for in, want := range map[string]string{
		"7423J07": "7423J07", "a.b_c+d-e": "a.b_c+d-e", "": "", "has space": "",
		"x:y": "", "äöü": "", string(make([]byte, 65)): "",
	} {
		if got := cleanSerial(in); got != want {
			t.Errorf("cleanSerial(%q) = %q, want %q", in, got, want)
		}
	}
}
