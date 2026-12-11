package guest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// IceWM writes the theme, the preferences with the wallpaper, and title
// buttons IceWM can read: XPMs twice as high as wide, every row as wide
// as the header says.
func TestIceWM(t *testing.T) {
	dir := t.TempDir()
	if err := IceWM(dir, "/run/user/1000/wall.png"); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	prefs := read("preferences")
	for _, want := range []string{`DesktopBackgroundImage="/run/user/1000/wall.png"`, "DesktopBackgroundScaled=1",
		"DesktopBackgroundCenter=0", `KeySysWorkspace4="Super+4"`, "ShowSettingsMenu=0"} {
		if !strings.Contains(prefs, want) {
			t.Errorf("preferences: no %q", want)
		}
	}
	if !strings.Contains(read("theme"), "vmchamp/default.theme") || !strings.Contains(read("themes/vmchamp/default.theme"), "Look=flat") {
		t.Error("theme not vmchamp's")
	}
	if start := read("themes/vmchamp/taskbar/start.xpm"); !strings.Contains(start, `"20 20 2 1"`) || strings.Count(start, `"...##`) != 6 {
		t.Errorf("start button:\n%s", start)
	}
	if !strings.Contains(read("menu"), "exec xterm") {
		t.Error("menu: no terminal")
	}
	for _, kind := range []string{"close", "maximize", "minimize", "restore"} {
		for _, state := range []string{"A", "I", "O"} {
			lines := strings.Split(strings.TrimSpace(read("themes/vmchamp/"+kind+state+".xpm")), "\n")
			if lines[2] != `"26 52 4 1",` {
				t.Fatalf("%s%s header %s", kind, state, lines[2])
			}
			rows := lines[7 : len(lines)-1]
			if len(rows) != 52 {
				t.Fatalf("%s%s: %d rows", kind, state, len(rows))
			}
			for _, r := range rows {
				if r = strings.TrimSuffix(r, ","); len(r) != 26+2 {
					t.Fatalf("%s%s: row %s", kind, state, r)
				}
			}
		}
	}
	// Without a wallpaper: the color only.
	if err := IceWM(dir, ""); err != nil {
		t.Fatal(err)
	}
	if p := read("preferences"); strings.Contains(p, "DesktopBackgroundImage") || !strings.Contains(p, "DesktopBackgroundColor") {
		t.Errorf("preferences without a wallpaper:\n%s", p)
	}
}
