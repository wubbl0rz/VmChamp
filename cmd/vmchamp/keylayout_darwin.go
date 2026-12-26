package main

import (
	"os/exec"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// hostKeyboardLayout is the X layout of the Mac's current keyboard
// layout, none if unknown.
func hostKeyboardLayout() guest.Keyboard {
	out, err := exec.Command("/usr/bin/defaults", "read", "com.apple.HIToolbox", "AppleCurrentKeyboardLayoutInputSourceID").Output()
	if err != nil {
		return guest.Keyboard{}
	}
	return xkbOfMac(strings.TrimSpace(string(out)))
}
