package usb

import (
	"bytes"
	"fmt"
	"os/exec"
)

// Host lists the Mac's USB devices (ParseIOReg): keyboards, pointing
// devices and hubs left out.
func Host() ([]Device, error) {
	out, err := exec.Command("/usr/sbin/ioreg", IORegArgs...).Output()
	if err != nil {
		return nil, fmt.Errorf("ioreg: %w", err)
	}
	devs, err := ParseIOReg(bytes.NewReader(out))
	return append(devs, testDevices...), err
}

// testDevices are added to Host's list (tag usbvirtual).
var testDevices []Device

// Usable: on a Mac a machine gets a device through the USB helper, so any
// device the list shows is usable once the helper is installed.
func Usable(Device) bool { return HelperInstalled() }

// noAccessWhy is Match.Why for a device without the helper.
const noAccessWhy = "the USB helper is not installed on this Mac: vmchamp setup installs it"
