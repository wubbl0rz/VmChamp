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

// The Mac's variant first, the plain layout where the machine has none;
// nothing a shell would read goes in.
func TestLayoutCommand(t *testing.T) {
	c := layoutCommand(guest.Keyboard{Layout: "de", Variant: "mac"})
	if !strings.HasSuffix(c, "setxkbmap -option lv3:ralt_switch -layout de -variant mac 2>/dev/null || setxkbmap -option lv3:ralt_switch -layout de -variant ''") {
		t.Errorf("de:mac: %s", c)
	}
	if c := layoutCommand(guest.Keyboard{Layout: "pl"}); strings.Contains(c, "2>/dev/null ||") || !strings.HasSuffix(c, "-layout pl -variant ''") {
		t.Errorf("pl: %s", c)
	}
	for _, kb := range []guest.Keyboard{{}, {Layout: "de;id"}, {Layout: "de", Variant: "$(id)"}} {
		if c := layoutCommand(kb); c != "" {
			t.Errorf("%+v: %s", kb, c)
		}
	}
}
