package main

import (
	"os/exec"
	"strings"
)

// macLayouts are macOS keyboard layouts (com.apple.keylayout.NAME) by
// their X keyboard layout.
var macLayouts = map[string]string{
	"ABC": "us", "US": "us", "USExtended": "us", "British": "gb", "British-PC": "gb",
	"German": "de", "Austrian": "at", "SwissGerman": "ch",
	"French": "fr", "French-PC": "fr", "Belgian": "be", "Spanish": "es", "Spanish-ISO": "es",
	"Italian": "it", "Italian-Pro": "it", "Dutch": "nl", "Swedish": "se", "Swedish-Pro": "se",
	"Norwegian": "no", "Danish": "dk", "Finnish": "fi", "Polish": "pl", "PolishPro": "pl",
	"Portuguese": "pt", "Brazilian": "br", "Czech": "cz", "Czech-QWERTY": "cz",
}

// hostKeyboardLayout is the X layout of the Mac's current keyboard
// layout, "" if unknown.
func hostKeyboardLayout() string {
	out, err := exec.Command("/usr/bin/defaults", "read", "com.apple.HIToolbox", "AppleCurrentKeyboardLayoutInputSourceID").Output()
	if err != nil {
		return ""
	}
	return xkbOfMac(strings.TrimSpace(string(out)))
}

// xkbOfMac is the X layout of the macOS input source id.
func xkbOfMac(id string) string {
	name, ok := strings.CutPrefix(id, "com.apple.keylayout.")
	if !ok {
		return ""
	}
	if l := macLayouts[name]; xkbLayoutRE.MatchString(l) {
		return l
	}
	return ""
}
