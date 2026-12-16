package main

import "testing"

// A console that ends with a reboot is a clean end on macOS only (review
// R3): on Linux QEMU reboots the guest, so the vm ending there is a crash.
func TestPoweredOff(t *testing.T) {
	reboot := []string{"[ 1.0] systemd-shutdown[1]: Rebooting.", "[ 1.1] reboot: Restarting system"}
	if poweredOff("linux", reboot) {
		t.Error("linux: a reboot counts as powered off")
	}
	if !poweredOff("darwin", reboot) {
		t.Error("darwin: a reboot is not a clean end")
	}
	for _, goos := range []string{"linux", "darwin"} {
		if !poweredOff(goos, []string{"x", "[ 2.0] reboot: Power down"}) {
			t.Errorf("%s: power down is not clean", goos)
		}
		if poweredOff(goos, []string{"Kernel panic - not syncing"}) {
			t.Errorf("%s: a panic is clean", goos)
		}
	}
}
