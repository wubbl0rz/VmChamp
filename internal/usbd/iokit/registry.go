package iokit

import (
	"regexp"

	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

// speedOf is a device's speed from its registry properties: "Device Speed"
// (usb/USB.h: 0 low, 1 full, 2 high, 3 and up super) or else "USBSpeed"
// (tIOUSBHostConnectionSpeed: 1 full, 2 low, 3 high, 4 to 6 super); -1 is
// a property that is not there.
func speedOf(deviceSpeed, usbSpeed int) uint32 {
	switch {
	case deviceSpeed == 0:
		return usbip.SpeedLow
	case deviceSpeed == 1:
		return usbip.SpeedFull
	case deviceSpeed == 2:
		return usbip.SpeedHigh
	case deviceSpeed >= 3:
		return usbip.SpeedSuper
	case usbSpeed == 2:
		return usbip.SpeedLow
	case usbSpeed == 3:
		return usbip.SpeedHigh
	case usbSpeed >= 4 && usbSpeed <= 6:
		return usbip.SpeedSuper
	}
	return usbip.SpeedFull
}

var serialRE = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

// cleanSerial is a serial number as usb.Spec may carry it, "" if it may not.
func cleanSerial(s string) string {
	if serialRE.MatchString(s) {
		return s
	}
	return ""
}
