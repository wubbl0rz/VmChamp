package main

import (
	"os"

	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// helperRepair says what self repair does about the USB helper: "remove"
// it (no saved project has devices), "update" it (another vmchamp's), or
// nothing (""), with the sudo steps for it.
func helperRepair() (string, []helperStep) {
	if !usb.HelperInstalled() {
		return "", nil
	}
	if len(settings.SavedDeviceSpecs()) == 0 {
		return "remove", helperRemoveSteps()
	}
	src, err := helperSource()
	if err != nil || helperNow(src) == helperCurrent {
		return "", nil
	}
	return "update", helperInstallSteps(src, os.Getuid())
}
