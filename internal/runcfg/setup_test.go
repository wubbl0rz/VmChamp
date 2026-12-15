package runcfg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The default setup keeps its entries at the top of ~/.ssh/vmchamp; every
// other config dir gets a subdir and an Include line of its own.
func TestSetupOf(t *testing.T) {
	home := "/home/u"
	for _, cfg := range []string{"", "/home/u/.config/vmchamp", "/home/u/.config/vmchamp/"} {
		if s := SetupOf(home, cfg); s.Own || s.Dir != SSHDir(home) || s.Include != IncludeLine {
			t.Errorf("default %q: %+v", cfg, s)
		}
	}
	a, b := SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	if !a.Own || a.Dir == b.Dir || a.Include == b.Include || filepath.Dir(a.Dir) != SSHDir(home) {
		t.Errorf("other setups: %+v %+v", a, b)
	}
	if want := "Include ~/.ssh/vmchamp/" + filepath.Base(a.Dir) + "/*.conf"; a.Include != want {
		t.Errorf("include %q, want %q", a.Include, want)
	}
	if SetupOf(home, "/var/tmp/a/config") != a {
		t.Error("not stable")
	}
}

// Two setups' Include lines live side by side: each is found, fixed and
// removed alone; the default's never matches another's line.
func TestIncludeTwoSetups(t *testing.T) {
	home := t.TempDir()
	other := SetupOf(home, "/var/tmp/x/config")
	if _, err := EnsureInclude(home, IncludeLine); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".ssh", "config")
	only := func() string { b, _ := os.ReadFile(cfg); return string(b) }
	if IncludeOf("", only(), other.Include) != IncludeMissing {
		t.Errorf("another setup's line seen in:\n%s", only())
	}
	if added, err := EnsureInclude(home, other.Include); err != nil || !added {
		t.Fatalf("other: %v %v", added, err)
	}
	if IncludeOf("", only(), IncludeLine) != IncludeTop || IncludeOf("", only(), other.Include) != IncludeTop {
		t.Errorf("both at the top:\n%s", only())
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || !ok {
		t.Fatalf("remove default: %v %v", ok, err)
	}
	if got := only(); HasInclude("", got, IncludeLine) || !HasInclude("", got, other.Include) {
		t.Errorf("removing the default's took the other's:\n%s", got)
	}
	// A default line left alone is not another setup's.
	if HasInclude("", "Include ~/.ssh/vmchamp/*.conf\n", other.Include) {
		t.Error("the default line counts as another setup's")
	}
	if ok, err := RemoveInclude(home, other.Include); err != nil || !ok {
		t.Fatalf("remove other: %v %v", ok, err)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Errorf("config vmchamp made is still there: %q", only())
	}
}

// Another setup's uninstall takes vmchamp's key only when nothing else
// is in ~/.ssh/vmchamp and the default setup has no Include.
func TestKeyOnlyFor(t *testing.T) {
	home := t.TempDir()
	s := SetupOf(home, "/var/tmp/a/config")
	if err := s.MkDir("/var/tmp/a/config"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"id_ed25519", "id_ed25519.pub", "key.lock"} {
		os.WriteFile(filepath.Join(SSHDir(home), f), nil, 0o600)
	}
	if KeyOnlyFor(home, SetupOf(home, "")) || !KeyOnlyFor(home, s) {
		t.Error("only the key and its subdir")
	}
	if _, err := EnsureInclude(home, IncludeLine); err != nil {
		t.Fatal(err)
	}
	if KeyOnlyFor(home, s) {
		t.Error("the default setup's Include is there")
	}
	RemoveInclude(home, IncludeLine)
	os.WriteFile(filepath.Join(SSHDir(home), "app.conf"), nil, 0o600)
	if KeyOnlyFor(home, s) {
		t.Error("the default setup's entry is there")
	}
}

// MkDir marks another setup's subdir with its config dir; OtherSetups
// names the subdirs of the others.
func TestOtherSetups(t *testing.T) {
	home := t.TempDir()
	a, b := SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	for cfg, s := range map[string]Setup{"/var/tmp/a/config": a, "/var/tmp/b/config": b} {
		if err := s.MkDir(cfg); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(a.Dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir: %v %v", fi, err)
	}
	if got := OtherSetups(home, a); !slices.Equal(got, []string{"/var/tmp/b/config"}) {
		t.Errorf("others of a: %q", got)
	}
	got := OtherSetups(home, SetupOf(home, ""))
	slices.Sort(got)
	if !slices.Equal(got, []string{"/var/tmp/a/config", "/var/tmp/b/config"}) {
		t.Errorf("others of the default: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(a.Dir, setupMark)); strings.TrimSpace(string(b)) != "/var/tmp/a/config" {
		t.Errorf("mark: %q", b)
	}
}
