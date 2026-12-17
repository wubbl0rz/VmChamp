package usb

import "os"

// The USB helper's files on a Mac (package usbd): vmchamp's own system
// files, written with sudo after a question.
const (
	HelperLabel  = "vmchamp.usbd"
	HelperPlist  = "/Library/LaunchDaemons/" + HelperLabel + ".plist"
	HelperBin    = "/Library/PrivilegedHelperTools/vmchamp-usbd"
	HelperSocket = "/var/run/vmchamp-usbd.sock"
)

// HelperInstalled tells whether the USB helper's files are there.
func HelperInstalled() bool {
	for _, f := range []string{HelperPlist, HelperBin} {
		if _, err := os.Stat(f); err != nil {
			return false
		}
	}
	return true
}
