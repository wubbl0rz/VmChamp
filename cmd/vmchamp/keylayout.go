package main

import (
	"fmt"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// macLayouts are macOS keyboard layouts (com.apple.keylayout.NAME) by
// their X keyboard layout. With the variant for the Mac where
// xkeyboard-config has one: Option types the Mac's characters then
// (German: Option+7 |, Option+L @, Option+N a dead ~), the plain layout
// has the PC's on AltGr. A layout named -PC is one of a PC keyboard.
var macLayouts = map[string]guest.Keyboard{
	"ABC": {Layout: "us", Variant: "mac"}, "US": {Layout: "us", Variant: "mac"},
	"USExtended": {Layout: "us", Variant: "mac"}, "USInternational-PC": {Layout: "us", Variant: "intl"},
	"British": {Layout: "gb", Variant: "mac"}, "British-PC": {Layout: "gb"},
	"German": {Layout: "de", Variant: "mac"}, "German-DIN-2137": {Layout: "de", Variant: "mac"},
	"ABC-QWERTZ": {Layout: "de", Variant: "mac"}, "Austrian": {Layout: "at", Variant: "mac"},
	"SwissGerman": {Layout: "ch", Variant: "de_mac"}, "SwissFrench": {Layout: "ch", Variant: "fr_mac"},
	"French": {Layout: "fr", Variant: "mac"}, "ABC-AZERTY": {Layout: "fr", Variant: "mac"}, "French-PC": {Layout: "fr"},
	"Belgian": {Layout: "be"}, "Spanish": {Layout: "es"}, "Spanish-ISO": {Layout: "es"},
	"Italian": {Layout: "it"}, "Italian-Pro": {Layout: "it", Variant: "mac"}, "Dutch": {Layout: "nl", Variant: "mac"},
	"Swedish": {Layout: "se", Variant: "mac"}, "Swedish-Pro": {Layout: "se", Variant: "mac"},
	"Norwegian": {Layout: "no", Variant: "mac"}, "Danish": {Layout: "dk", Variant: "mac"},
	"Finnish": {Layout: "fi", Variant: "mac"}, "Polish": {Layout: "pl"}, "PolishPro": {Layout: "pl"},
	"Portuguese": {Layout: "pt", Variant: "mac"}, "Brazilian": {Layout: "br"},
	"Czech": {Layout: "cz"}, "Czech-QWERTY": {Layout: "cz", Variant: "qwerty"},
}

// xkbOfMac is the X layout of the macOS input source id, none if unknown.
func xkbOfMac(id string) guest.Keyboard {
	name, ok := strings.CutPrefix(id, "com.apple.keylayout.")
	if !ok {
		return guest.Keyboard{}
	}
	return macLayouts[name]
}

// layoutCommand sets kb on the machine's desktop, "" for none (or one
// guest.ParseKeyboard refuses: it goes to a shell). An xkeyboard-config
// without the variant gives the plain layout, one without the layout
// keeps what the desktop has. Without setxkbmap (AlmaLinux 9, Arch)
// xkbcomp loads it, which Xvnc itself needs. lv3 (a Mac's host): the
// right Option key picks the third level in every layout (Norwegian's Mac
// variant leaves it Alt); elsewhere the layout says what the right Alt is.
func layoutCommand(kb guest.Keyboard, lv3 bool) string {
	if _, err := guest.ParseKeyboard(kb.String()); err != nil || kb.Layout == "" {
		return ""
	}
	set, option := "setxkbmap", ""
	if lv3 {
		set, option = "setxkbmap -option lv3:ralt_switch", "+level3(ralt_switch)"
	}
	comp := func(symbols string) string {
		return `echo 'xkb_keymap { xkb_keycodes { include "evdev+aliases(qwerty)" }; xkb_types { include "complete" }; ` +
			`xkb_compat { include "complete" }; xkb_symbols { include "pc+` + symbols + `+inet(evdev)` + option + `" }; };' | ` +
			fmt.Sprintf("xkbcomp -w0 -I/usr/share/X11/xkb - :%d", guest.DesktopDisplay)
	}
	bySet := []string{set + " -layout " + kb.Layout + " -variant ''"}
	byComp := []string{comp(kb.Layout)}
	if kb.Variant != "" {
		bySet = append([]string{set + " -layout " + kb.Layout + " -variant " + kb.Variant}, bySet...)
		byComp = append([]string{comp(kb.Layout + "(" + kb.Variant + ")")}, byComp...)
	}
	return fmt.Sprintf("export DISPLAY=:%d; { if command -v setxkbmap; then %s; else %s; fi; } >/dev/null 2>&1 || true",
		guest.DesktopDisplay, strings.Join(bySet, " || "), strings.Join(byComp, " || "))
}
