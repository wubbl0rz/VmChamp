package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// FuzzHostLayout: whatever the host's keyboard files and GNOME's sources
// hold, reading them never panics, and what hostKeyboard would pass on
// is a layout that parses back to itself or nothing.
func FuzzHostLayout(f *testing.F) {
	for _, s := range []string{
		"[Layout]\nLayoutList=de,us\nVariantList=nodeadkeys,\n",
		"XKBMODEL=\"pc105\"\nXKBLAYOUT=\"de\"\nXKBVARIANT=\"\"\n",
		"Section \"InputClass\"\n  Option \"XkbLayout\" \"de\"\n  Option \"XkbVariant\" \"nodeadkeys\"\nEndSection\n",
		"[('xkb', 'de+nodeadkeys'), ('xkb', 'us')]",
		"@as []",
	} {
		f.Add(s)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, s string) {
		p := filepath.Join(dir, "kb")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, lv := range [][2]string{
			pair(kxkbLayout(p)), pair(debianLayout(p)), pair(xorgLayout(p)), pair(gnomeSource(s)),
		} {
			l, v := lv[0], lv[1]
			if l == "" {
				continue
			}
			k := first(l)
			if v = first(v); v != "" {
				k += ":" + v
			}
			if kb, err := guest.ParseKeyboard(k); err == nil && kb.String() != k {
				t.Fatalf("%q reads as %q", k, kb.String())
			}
		}
	})
}

func pair(a, b string) [2]string { return [2]string{a, b} }
