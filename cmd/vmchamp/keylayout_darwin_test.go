package main

import "testing"

func TestXkbOfMac(t *testing.T) {
	for id, want := range map[string]string{
		"com.apple.keylayout.German":      "de",
		"com.apple.keylayout.ABC":         "us",
		"com.apple.keylayout.SwissGerman": "ch",
		"com.apple.keylayout.Klingon":     "",
		"com.apple.inputmethod.Kotoeri":   "",
		"":                                "",
	} {
		if got := xkbOfMac(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
	for name, l := range macLayouts {
		if !xkbLayoutRE.MatchString(l) {
			t.Errorf("%s: %q is nothing for setxkbmap", name, l)
		}
	}
}
