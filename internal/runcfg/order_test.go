package runcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The default setup's Include line comes before every other setup's: a
// line another setup adds goes right below it, and the default line added
// after another setup's goes above it, so `ssh NAME.vmchamp` reaches the
// default setup's NAME when two setups have one.
func TestIncludeDefaultFirst(t *testing.T) {
	home := t.TempDir()
	a, b := SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	cfg := filepath.Join(home, ".ssh", "config")
	read := func() string { s, _ := os.ReadFile(cfg); return string(s) }
	order := func(want ...string) {
		t.Helper()
		var got []string
		for line := range strings.Lines(read()) {
			if _, ok := includeSetup(line); ok {
				got = append(got, strings.TrimSpace(line))
			}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("order:\n%s\nwant %q", read(), want)
		}
	}
	mine := "# my hosts\nHost x\n  User y\n"
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	os.WriteFile(cfg, []byte(mine), 0o600)

	// Another setup first: at the top; then the default above it.
	if _, err := EnsureInclude(home, a.Include); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureInclude(home, IncludeLine); err != nil {
		t.Fatal(err)
	}
	order(IncludeLine, a.Include)
	// A third setup goes right below the default's line, not on top.
	if _, err := EnsureInclude(home, b.Include); err != nil {
		t.Fatal(err)
	}
	order(IncludeLine, b.Include, a.Include)
	for _, w := range []string{IncludeLine, a.Include, b.Include} {
		if IncludeOf(read(), w) != IncludeTop {
			t.Errorf("%s not at the top:\n%s", w, read())
		}
	}
	if !strings.HasSuffix(read(), mine) {
		t.Errorf("the user's lines changed:\n%s", read())
	}
	// Each comes out alone again; the user's lines stay.
	for _, w := range []string{a.Include, IncludeLine, b.Include} {
		if ok, err := RemoveInclude(home, w); err != nil || !ok {
			t.Fatalf("remove %s: %v %v", w, ok, err)
		}
	}
	if read() != mine {
		t.Errorf("left:\n%q", read())
	}
}

// A default line with no newline at its end: another setup's goes below.
// Below a Host line the default's line does not count: on top then.
func TestInsertInclude(t *testing.T) {
	other := SetupOf("/home/u", "/var/tmp/a/config")
	if got, want := insertInclude(IncludeLine, other.Include), IncludeLine+"\n"+other.Include+"\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	cfg := "Host x\n" + IncludeLine + "\n"
	if got := insertInclude(cfg, other.Include); !strings.HasPrefix(got, includeComment+"\n"+other.Include+"\n") {
		t.Errorf("%q", got)
	}
}

// Self repair's fix puts the default setup's line first when another
// setup's came before it (written by hand or by the vmchamp of fix A),
// from either setup; IncludeBehind says only the order was wrong.
func TestFixIncludeOrder(t *testing.T) {
	home := t.TempDir()
	other := SetupOf(home, "/var/tmp/a/config")
	cfg := filepath.Join(home, ".ssh", "config")
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	mine := "Host x\n  User y\n"
	wrong := includeComment + "\n" + other.Include + "\n" + includeComment + "\n" + IncludeLine + "\n\n" + mine
	for _, want := range []string{IncludeLine, other.Include} {
		os.WriteFile(cfg, []byte(wrong), 0o600)
		if s, err := FixInclude(home, want); err != nil || s != IncludeBehind {
			t.Fatalf("%s: %v %v", want, s, err)
		}
		b, _ := os.ReadFile(cfg)
		if !defaultFirst(string(b)) || !HasInclude(string(b), other.Include) || !strings.HasSuffix(string(b), mine) {
			t.Errorf("%s fixed to:\n%s", want, b)
		}
		if s, err := FixInclude(home, want); err != nil || s != IncludeTop {
			t.Errorf("%s again: %v %v", want, s, err)
		}
	}
	// Another setup's line missing, the default's there: added below it.
	os.WriteFile(cfg, []byte(includeComment+"\n"+IncludeLine+"\n\n"+mine), 0o600)
	if s, err := FixInclude(home, other.Include); err != nil || s != IncludeMissing {
		t.Fatalf("missing: %v %v", s, err)
	}
	if b, _ := os.ReadFile(cfg); string(b) != includeComment+"\n"+IncludeLine+"\n"+other.Include+"\n\n"+mine {
		t.Errorf("added:\n%s", b)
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

// ReachedBy names the setup whose NAME `ssh NAME.vmchamp` reaches when it
// is not this one's: the first Include line with an entry NAME.
func TestReachedBy(t *testing.T) {
	home := t.TempDir()
	def := SetupOf(home, "")
	a, b := SetupOf(home, "/var/tmp/a/config"), SetupOf(home, "/var/tmp/b/config")
	for s, dir := range map[*Setup]string{&def: "", &a: "/var/tmp/a/config", &b: "/var/tmp/b/config"} {
		if err := s.MkDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(s Setup, name string) {
		if err := os.WriteFile(filepath.Join(s.Dir, name+".conf"), []byte("Host "+name+".vmchamp\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entry(def, "web")
	entry(a, "web")
	entry(a, "api")
	entry(b, "api")
	entry(b, "db")
	if (ReachedBy(home, a, "web") != Reached{}) {
		t.Error("no ~/.ssh/config: something reached")
	}
	for _, w := range []string{a.Include, IncludeLine, b.Include} {
		if _, err := EnsureInclude(home, w); err != nil {
			t.Fatal(err)
		}
	}
	// The order now: default, b, a.
	for _, c := range []struct {
		s    Setup
		name string
		want Reached
	}{
		{def, "web", Reached{}},
		{a, "web", Reached{Other: true, Default: true}},
		{a, "api", Reached{Other: true, ConfigDir: "/var/tmp/b/config"}},
		{b, "api", Reached{}},
		{b, "db", Reached{}},
		{a, "none", Reached{}},
	} {
		if got := ReachedBy(home, c.s, c.name); got != c.want {
			t.Errorf("%s from %s: %+v, want %+v", c.name, c.s.Dir, got, c.want)
		}
	}
	// The default setup behind another's (order changed by hand): it is
	// told too.
	os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(a.Include+"\n"+IncludeLine+"\n"), 0o600)
	if got := ReachedBy(home, def, "web"); got != (Reached{Other: true, ConfigDir: "/var/tmp/a/config"}) {
		t.Errorf("default behind: %+v", got)
	}
}
