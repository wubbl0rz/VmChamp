package runcfg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each setup's Include line goes on top of ~/.ssh/config, whatever the
// order (the aliases differ, so none needs to come first), and comes out
// alone again, the others' and the user's lines staying; no line counts as
// another setup's.
func TestIncludeSetups(t *testing.T) {
	home := t.TempDir()
	a, b := SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	cfg := filepath.Join(home, ".ssh", "config")
	read := func() string { s, _ := os.ReadFile(cfg); return string(s) }
	mine := "# my hosts\nHost x\n  User y\n"
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	os.WriteFile(cfg, []byte(mine), 0o600)
	all := []string{a.Include, IncludeLine, b.Include}
	for _, w := range all {
		if IncludeOf("", read(), w) != IncludeMissing {
			t.Errorf("%s seen in:\n%s", w, read())
		}
		if added, err := EnsureInclude(home, w); err != nil || !added {
			t.Fatalf("add %s: %v %v", w, added, err)
		}
	}
	for _, w := range []string{IncludeLine, a.Include, b.Include} {
		if IncludeOf("", read(), w) != IncludeTop {
			t.Errorf("%s not at the top:\n%s", w, read())
		}
	}
	if !strings.HasSuffix(read(), mine) {
		t.Errorf("the user's lines changed:\n%s", read())
	}
	for i, w := range all {
		if ok, err := RemoveInclude(home, w); err != nil || !ok {
			t.Fatalf("remove %s: %v %v", w, ok, err)
		}
		for j, o := range all {
			if HasInclude("", read(), o) != (j > i) {
				t.Errorf("after removing %s: %s there is %v:\n%s", w, o, j <= i, read())
			}
		}
	}
	if read() != mine {
		t.Errorf("left:\n%q", read())
	}
}

// Another setup's fix with no default line in ~/.ssh/config adds none:
// only the default setup adds its line (weekly 2026-12-11: self repair
// under VMCHAMP_DIR wrote the default Include, uninstall left it).
func TestFixIncludeNoDefault(t *testing.T) {
	home := t.TempDir()
	other := SetupOf(home, "/var/tmp/a/config")
	cfg := filepath.Join(home, ".ssh", "config")
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	mine := "Host x\n  User y\n"
	want := includeComment + "\n" + other.Include + "\n\n" + mine
	for _, start := range []string{mine, want} {
		os.WriteFile(cfg, []byte(start), 0o600)
		if _, err := FixInclude(home, other.Include); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(cfg); string(b) != want {
			t.Errorf("from %q:\n%s", start, b)
		}
	}
	if ok, err := RemoveInclude(home, other.Include); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if b, _ := os.ReadFile(cfg); strings.Contains(string(b), "vmchamp") {
		t.Errorf("left:\n%s", b)
	}
}

// F104: the default setup's machine web is ssh web.vmchamp, another
// setup's web is web.ID.vmchamp, its ID the first 4 hex digits of its
// subdir's hash; through ~/.ssh/config each alias reaches its own
// setup's machine, whichever Include comes first. Before, both were
// web.vmchamp and ssh took the first one.
func TestSetupAliases(t *testing.T) {
	home := t.TempDir()
	def, a, b := SetupOf(home, ""), SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	if def.ID != "" || def.Alias("web") != "web.vmchamp" {
		t.Errorf("default: %q %q", def.ID, def.Alias("web"))
	}
	for _, s := range []Setup{a, b} {
		if len(s.ID) != 4 || !strings.HasPrefix(filepath.Base(s.Dir), setupPrefix+s.ID) || s.ID != idOf(filepath.Base(s.Dir)) {
			t.Errorf("ID %q of %s", s.ID, s.Dir)
		}
		if s.Alias("web") != "web."+s.ID+".vmchamp" || s.OpenAlias("web") != "open.web."+s.ID+".vmchamp" || s.RootAlias("web") != "root.web."+s.ID+".vmchamp" {
			t.Errorf("aliases %q %q %q", s.Alias("web"), s.OpenAlias("web"), s.RootAlias("web"))
		}
	}
	if a.ID == b.ID || SetupOf(home, "/var/tmp/a/config/").ID != a.ID {
		t.Errorf("IDs %q %q: not stable or the same", a.ID, b.ID)
	}

	// Both setups' web in one ~/.ssh/config, another setup's line first.
	port := map[string]int{def.Dir: 2201, a.Dir: 2202, b.Dir: 2203}
	for _, s := range []struct {
		s   Setup
		dir string
	}{{a, "/var/tmp/a/config"}, {def, ""}, {b, "/var/tmp/b/config"}} {
		if err := s.s.MkDir(s.dir); err != nil {
			t.Fatal(err)
		}
		h := SSHHost{Name: "web", Setup: s.s.ID, User: "dev", Port: port[s.s.Dir], RootIdentityFile: "/r"}
		if err := os.WriteFile(filepath.Join(s.s.Dir, "web.conf"), []byte(SSHConfig(h)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureInclude(home, s.s.Include); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []Setup{def, a, b} {
		if r := ReachedBy(home, s, "web"); r.Other {
			t.Errorf("%s: reaches %+v", s.Dir, r)
		}
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	// ssh reads ~ as the real home: the config spelled out.
	cfg, _ := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	user := filepath.Join(home, "user-config")
	os.WriteFile(user, []byte(strings.ReplaceAll(string(cfg), "~/", home+"/")), 0o600)
	for _, s := range []Setup{def, a, b} {
		for _, alias := range []string{s.Alias("web"), s.OpenAlias("web"), s.RootAlias("web")} {
			out, err := exec.Command("ssh", "-G", "-F", user, alias).Output()
			if err != nil {
				t.Fatalf("ssh -G %s: %v", alias, err)
			}
			if want := fmt.Sprintf("\nport %d\n", port[s.Dir]); !strings.Contains(string(out), want) {
				t.Errorf("ssh -G %s: not its setup's machine (want%s):\n%s", alias, want, out)
			}
		}
	}
}

// Two setups with the same ID (1 in 65536) and a machine of the same
// name share its aliases: ReachedBy names the setup whose entry ssh
// takes (the first Include line among those with that ID and an entry
// NAME), so vmchamp-open refuses in the other. A setup of another ID or
// the default one never counts.
func TestReachedBy(t *testing.T) {
	home := t.TempDir()
	def := SetupOf(home, "")
	a := SetupOf(home, "/var/tmp/a/config")
	// A config dir whose setup has a's ID.
	twinDir := ""
	for i := 0; twinDir == ""; i++ {
		d := fmt.Sprintf("/var/tmp/twin%d/config", i)
		if SetupOf(home, d).ID == a.ID {
			twinDir = d
		}
	}
	twin := SetupOf(home, twinDir)
	b := SetupOf(home, "/var/tmp/b/config")
	for _, s := range []struct {
		s   Setup
		dir string
	}{{def, ""}, {a, "/var/tmp/a/config"}, {twin, twinDir}, {b, "/var/tmp/b/config"}} {
		if err := s.s.MkDir(s.dir); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(s Setup, name string) {
		if err := os.WriteFile(filepath.Join(s.Dir, name+".conf"), []byte("Host "+s.Alias(name)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entry(def, "web")
	entry(b, "web")
	entry(a, "web")
	entry(twin, "web")
	entry(twin, "api")
	entry(a, "db")
	if (ReachedBy(home, a, "web") != Reached{}) {
		t.Error("no ~/.ssh/config: something reached")
	}
	// The order now: b, twin, a, default (each on top).
	for _, w := range []string{IncludeLine, a.Include, twin.Include, b.Include} {
		if _, err := EnsureInclude(home, w); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		s    Setup
		name string
		want Reached
	}{
		{def, "web", Reached{}},
		{b, "web", Reached{}},
		{a, "web", Reached{Other: true, ConfigDir: twinDir}},
		{twin, "web", Reached{}},
		{twin, "api", Reached{}},
		{a, "db", Reached{}},
		{a, "none", Reached{}},
	} {
		if got := ReachedBy(home, c.s, c.name); got != c.want {
			t.Errorf("%s from %s: %+v, want %+v", c.name, c.s.Dir, got, c.want)
		}
	}
}
