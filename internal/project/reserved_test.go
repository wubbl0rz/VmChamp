package project

import (
	"path/filepath"
	"testing"
)

// vmchamp-auth and vmchamp-builder are never a project's name; in the
// default setup neither is a name whose machine name is one of vmchamp's
// VMs (builder, builder-bootstrap). Another setup's machines carry its ID,
// so there builder is an ordinary name.
func TestReserved(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, x := range []string{DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	want := map[string]string{
		"vmchamp-auth":      "vmchamp-auth is the login machine of vmchamp auth",
		"vmchamp-builder":   "vmchamp-builder is the builder vm",
		"builder":           "the name builder gives the machine vmchamp-builder, the name of the builder vm",
		"builder-bootstrap": "the name builder-bootstrap gives the machine vmchamp-builder-bootstrap, the VM that makes the builder",
		"auth":              "",
		"builder-vm":        "",
		"mine":              "",
	}
	for n, w := range want {
		if got := ReservedWhy(n); got != w || Reserved(n) != (w != "") {
			t.Errorf("default setup, %s: %q, want %q", n, got, w)
		}
	}
	if (&Project{Name: "builder"}).VM() != BuilderName {
		t.Errorf("the default setup's machine builder: %s", (&Project{Name: "builder"}).VM())
	}
	t.Setenv(DirEnv, filepath.Join(home, "a"))
	for n, w := range map[string]bool{"builder": false, "builder-bootstrap": false, "vmchamp-builder": true, "vmchamp-auth": true} {
		if Reserved(n) != w {
			t.Errorf("another setup, %s: %v", n, !w)
		}
	}
}
