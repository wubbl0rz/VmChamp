package guest

import (
	"slices"
	"testing"
)

func TestFamilyOfID(t *testing.T) {
	for _, c := range []struct {
		id   string
		like []string
		want string
	}{
		{"debian", nil, "debian"},
		{"ubuntu", []string{"debian"}, "ubuntu"},
		{"fedora", nil, "fedora"},
		{"almalinux", []string{"rhel", "centos", "fedora"}, "rhel"},
		{"arch", nil, "arch"},
		{"cachyos", []string{"arch"}, "arch"},
		{"linuxmint", []string{"ubuntu", "debian"}, "ubuntu"},
		{"rocky", []string{"rhel", "centos", "fedora"}, "rhel"},
		{"gentoo", nil, ""},
	} {
		if got := FamilyOfID(c.id, c.like); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.id, c.like, got, c.want)
		}
	}
}

func TestScriptEnv(t *testing.T) {
	got := ScriptEnv("rhel", "vm", "champ", "almalinux", "9.6")
	want := []string{"VMCHAMP_FAMILY=rhel", "VMCHAMP_PKG=dnf", "VMCHAMP_KIND=vm", "VMCHAMP_USER=champ", "ID=almalinux", "VERSION_ID=9.6"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	for f, pm := range map[string]string{"debian": "apt", "ubuntu": "apt", "fedora": "dnf", "rhel": "dnf", "arch": "pacman", "": ""} {
		if PkgOfFamily(f) != pm {
			t.Errorf("%s: %s", f, PkgOfFamily(f))
		}
	}
}

func TestInstallArgsKind(t *testing.T) {
	o, err := ParseInstallArgs([]string{"--user=champ", "--kind=container", "--", "docker"})
	if err != nil || o.Kind != "container" || o.User != "champ" || !slices.Equal(o.Names, []string{"docker"}) {
		t.Fatalf("%+v %v", o, err)
	}
}
