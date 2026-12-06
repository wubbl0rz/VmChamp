package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyKeepsToDir(t *testing.T) {
	renamed := (&Project{Dir: "/src/app", Name: "other"}).Key()
	if want := (&Project{Dir: "/src/app", Name: "app"}).Key(); renamed != want {
		t.Errorf("renamed project has key %s, want %s", renamed, want)
	}
	foo, bar, dir := Scratch("foo").Key(), Scratch("bar").Key(), (&Project{Dir: "/x/foo", Name: "foo"}).Key()
	if foo == bar || foo == dir {
		t.Errorf("keys not apart: scratch foo %s, scratch bar %s, /x/foo %s", foo, bar, dir)
	}
	if n := RandomName(); !ValidName(n) {
		t.Errorf("RandomName %q is no valid name", n)
	}
}

func TestBridgeFiles(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache) // os.UserCacheDir on Linux
	t.Setenv("HOME", t.TempDir())
	p := &Project{Dir: "/src/app", Name: "app"}
	q := &Project{Dir: "/other/app", Name: "app"}
	built, err := p.BuildLogFile()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "vmchamp", "projects")
	for name, f := range map[string]func() (string, error){
		".bridge.lock": p.BridgeLockFile,
		".bridge.log":  p.BridgeLogFile,
	} {
		got, err := f()
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(got) != filepath.Dir(built) || filepath.Dir(got) != dir {
			t.Errorf("%s: %s not next to %s", name, got, built)
		}
		if want := p.key() + name; filepath.Base(got) != want {
			t.Errorf("%s: got %s, want %s", name, filepath.Base(got), want)
		}
	}
	a, _ := p.BridgeLockFile()
	b, _ := q.BridgeLockFile()
	if a == b {
		t.Errorf("same lock for two projects named app: %s", a)
	}
}

func TestDirsOfAll(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/c")
	t.Setenv("XDG_DATA_HOME", "/d")
	t.Setenv("XDG_CONFIG_HOME", "/cf")
	p := &Project{Dir: "/src/app", Name: "app"}
	for _, c := range []struct {
		dir  func() (string, error)
		file func() (string, error)
	}{
		{HomesDir, p.HomeDir},
		{SettingsDir, p.SettingsFile},
		{ProjectsCacheDir, p.BuildLogFile},
		{ProjectsCacheDir, p.BridgeLogFile},
	} {
		d, _ := c.dir()
		f, _ := c.file()
		if filepath.Dir(f) != d {
			t.Errorf("%s not in %s", f, d)
		}
	}
	if k := p.Key(); k != p.key() || len(k) != len("app-")+8 {
		t.Errorf("Key = %q", k)
	}
}

// RulesFile is next to SettingsFile, for a scratch machine too.
func TestAllowFile(t *testing.T) {
	conf := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", conf)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, p := range []*Project{{Dir: t.TempDir(), Name: "app"}, Scratch("tmp")} {
		got, err := p.RulesFile()
		if err != nil {
			t.Fatal(err)
		}
		set, _ := p.SettingsFile()
		if filepath.Dir(got) != filepath.Dir(set) || filepath.Base(got) != p.Key()+".rules" {
			t.Errorf("%s: rules %s, settings %s", p.Name, got, set)
		}
	}
}

// Rules that lie, after symlinks, in the project directory or
// the home on the host is refused: the machine writes there.
func TestAllowFileRefused(t *testing.T) {
	dir := t.TempDir()
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	p := &Project{Dir: dir, Name: "app"}
	home, _ := p.HomeDir()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	link := func(conf, to string) {
		t.Helper()
		projects := filepath.Join(conf, "vmchamp", "projects")
		if err := os.MkdirAll(projects, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(projects, p.Key()+".rules")); err != nil {
			t.Fatal(err)
		}
	}
	for name, setup := range map[string]func() string{
		// The whole config dir in the project.
		"config in the project": func() string { return filepath.Join(dir, ".config") },
		// A symlink into the project, to a file not there yet.
		"dangling link to the project": func() string { c := t.TempDir(); link(c, filepath.Join(dir, "allow")); return c },
		// A symlink to an existing file in the home.
		"link to the home": func() string {
			c := t.TempDir()
			f := filepath.Join(home, "allow")
			os.WriteFile(f, nil, 0o600)
			link(c, f)
			return c
		},
		// NETD-6: a link in the project on the way, to a dir outside:
		// the resolved path lies outside, but the machine can repoint it.
		"config dir through a link in the project": func() string {
			l := filepath.Join(dir, "cfg-link")
			os.Symlink(t.TempDir(), l)
			return l
		},
		// A symlinked dir on the way.
		"projects dir linked into the home": func() string {
			c := t.TempDir()
			os.MkdirAll(filepath.Join(c, "vmchamp"), 0o700)
			os.MkdirAll(filepath.Join(home, "p"), 0o700)
			os.Symlink(filepath.Join(home, "p"), filepath.Join(c, "vmchamp", "projects"))
			return c
		},
	} {
		t.Setenv("XDG_CONFIG_HOME", setup())
		if path, err := p.SafeRulesFile(); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Errorf("%s: %q, %v", name, path, err)
		}
	}
	// A link elsewhere is fine.
	c := t.TempDir()
	link(c, filepath.Join(t.TempDir(), "allow"))
	t.Setenv("XDG_CONFIG_HOME", c)
	if _, err := p.SafeRulesFile(); err != nil {
		t.Errorf("link elsewhere: %v", err)
	}
	// A scratch machine has no directory, only its home.
	s := Scratch("tmp")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := s.SafeRulesFile(); err != nil {
		t.Errorf("scratch: %v", err)
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		path, root string
		want       bool
	}{
		{"/a/b", "/a", true}, {"/a", "/a", true}, {"/ab", "/a", false}, {"/", "/a", false}, {"/a/..b", "/a", true},
	} {
		if got := within(c.path, c.root); got != c.want {
			t.Errorf("within(%s, %s) = %v", c.path, c.root, got)
		}
	}
}
