package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

func TestXkbOfMac(t *testing.T) {
	for id, want := range map[string]string{
		"com.apple.keylayout.German":          "de:mac",
		"com.apple.keylayout.German-DIN-2137": "de:mac",
		"com.apple.keylayout.ABC":             "us:mac",
		"com.apple.keylayout.SwissGerman":     "ch:de_mac",
		"com.apple.keylayout.British-PC":      "gb",
		"com.apple.keylayout.Polish":          "pl",
		"com.apple.keylayout.Klingon":         "",
		"com.apple.inputmethod.Kotoeri":       "",
		"":                                    "",
	} {
		if got := xkbOfMac(id).String(); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
	for name, kb := range macLayouts {
		if got, err := guest.ParseKeyboard(kb.String()); err != nil || got != kb {
			t.Errorf("%s: %q is nothing for setxkbmap: %v", name, kb, err)
		}
	}
}

// The variant first, the plain layout where the machine has none, xkbcomp
// where there is no setxkbmap; never a failure, and nothing a shell would
// read goes in.
func TestLayoutCommand(t *testing.T) {
	has := func(c string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(c, w) {
				t.Errorf("no %q in\n%s", w, c)
			}
		}
		if !strings.HasSuffix(c, "|| true") {
			t.Errorf("it can fail: %s", c)
		}
	}
	has(layoutCommand(guest.Keyboard{Layout: "de", Variant: "mac"}, true),
		"then setxkbmap -option lv3:ralt_switch -layout de -variant mac || setxkbmap -option lv3:ralt_switch -layout de -variant ''; else",
		`"pc+de(mac)+inet(evdev)+level3(ralt_switch)"`, `"pc+de+inet(evdev)+level3(ralt_switch)"`)
	c := layoutCommand(guest.Keyboard{Layout: "us", Variant: "intl"}, false)
	has(c, "then setxkbmap -layout us -variant intl || setxkbmap -layout us -variant ''; else", `"pc+us(intl)+inet(evdev)"`)
	if strings.Contains(c, "ralt_switch") {
		t.Errorf("the right Alt of a Linux host: %s", c)
	}
	c = layoutCommand(guest.Keyboard{Layout: "pl"}, false)
	has(c, "then setxkbmap -layout pl -variant ''; else", `"pc+pl+inet(evdev)"`)
	for _, kb := range []guest.Keyboard{{}, {Layout: "de;id"}, {Layout: "de", Variant: "$(id)"}} {
		if c := layoutCommand(kb, false); c != "" {
			t.Errorf("%+v: %s", kb, c)
		}
	}
}
