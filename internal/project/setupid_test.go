package project

import (
	"path/filepath"
	"regexp"
	"testing"
)

// The default setup's machine names stay vmchamp-NAME; another setup's
// carry its ID, so two setups never share a machine name on one engine.
func TestMachineNameBySetup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, x := range []string{DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	p := &Project{Name: "auth"}
	if SetupID() != "" || p.VM() != "vmchamp-auth" || NameOf("vmchamp-auth") != "auth" {
		t.Fatalf("default setup: ID %q, machine %s, name %s", SetupID(), p.VM(), NameOf("vmchamp-auth"))
	}
	// ~/.config/vmchamp named by XDG_CONFIG_HOME is the default setup too.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if SetupID() != "" {
		t.Errorf("XDG_CONFIG_HOME=~/.config: ID %q", SetupID())
	}

	t.Setenv(DirEnv, filepath.Join(home, "a"))
	a, vmA := SetupID(), p.VM()
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(a) || vmA != "vmchamp-"+a+"-auth" || NameOf(vmA) != "auth" {
		t.Errorf("setup a: ID %q, machine %s, name %s", a, vmA, NameOf(vmA))
	}
	if a != SetupHash(home, filepath.Join(home, "a", "config")) {
		t.Errorf("SetupID %q is not SetupHash of its config dir", a)
	}
	// Names that are not this setup's machines': as they are.
	t.Setenv(DirEnv, filepath.Join(home, "b"))
	if b := SetupID(); b == a || p.VM() == vmA {
		t.Errorf("setup b: ID %q, machine %s (a's: %q, %s)", b, p.VM(), a, vmA)
	}
	for _, other := range []string{vmA, "vmchamp-auth", "vmchamp-builder-vm"} {
		if got := NameOf(other); got != other {
			t.Errorf("as b: NameOf(%s) = %s, want it unchanged", other, got)
		}
	}
}
