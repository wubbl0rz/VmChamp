package guest

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Labwc writes well-formed XML, the IceWM desktop's colours and the
// wallpaper into its dir, nothing else.
func TestLabwcConfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	if err := Labwc(dir, "/run/user/1000/vmchamp-labwc/wallpaper.jpg"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"rc.xml", "menu.xml"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		d := xml.NewDecoder(strings.NewReader(string(b)))
		for {
			if _, err := d.Token(); err != nil {
				if err.Error() != "EOF" {
					t.Fatalf("%s: %v", f, err)
				}
				break
			}
		}
	}
	read := func(f string) string { b, _ := os.ReadFile(filepath.Join(dir, f)); return string(b) }
	if th := read("themerc-override"); !strings.Contains(th, "window.active.title.bg.color: "+iceTitle) || !strings.Contains(th, "menu.items.active.text.color: "+iceGold) {
		t.Errorf("theme:\n%s", th)
	}
	if a := read("autostart"); !strings.Contains(a, "swaybg -c '"+iceBG+"' -m fill -i '/run/user/1000/vmchamp-labwc/wallpaper.jpg'") || !strings.Contains(a, "waybar -c '"+dir+"/waybar.jsonc'") {
		t.Errorf("autostart:\n%s", a)
	}
	if rc := read("rc.xml"); !strings.Contains(rc, "foot -c "+dir+"/foot.ini") {
		t.Errorf("rc.xml has no terminal:\n%s", rc)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
}
