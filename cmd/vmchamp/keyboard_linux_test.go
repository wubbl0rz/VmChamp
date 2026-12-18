package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostKeyboardSources(t *testing.T) {
	d := t.TempDir()
	w := func(name, s string) string {
		p := filepath.Join(d, name)
		os.WriteFile(p, []byte(s), 0o644)
		return p
	}
	if l, v := kxkbLayout(w("kxkbrc", "[Layout]\nLayoutList=de,us\nUse=true\nVariantList=nodeadkeys,\n")); l != "de,us" || first(l) != "de" || first(v) != "nodeadkeys" {
		t.Errorf("kxkbrc: %q %q", l, v)
	}
	if l, v := debianLayout(w("keyboard", "XKBMODEL=\"pc105\"\nXKBLAYOUT=\"de\"\nXKBVARIANT=\"\"\n")); l != "de" || v != "" {
		t.Errorf("debian: %q %q", l, v)
	}
	if l, v := xorgLayout(w("00-keyboard.conf", "Section \"InputClass\"\n  Option \"XkbLayout\" \"fr\"\n  Option \"XkbVariant\" \"bepo\"\nEndSection\n")); l != "fr" || v != "bepo" {
		t.Errorf("xorg: %q %q", l, v)
	}
	if l, v := gnomeSource("[('xkb', 'de+nodeadkeys'), ('xkb', 'us')]\n"); l != "de" || v != "nodeadkeys" {
		t.Errorf("gnome: %q %q", l, v)
	}
	if l, _ := gnomeSource("@a(ss) []\n"); l != "" {
		t.Errorf("gnome empty: %q", l)
	}
}
