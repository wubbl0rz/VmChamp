package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// placeHost makes a host of its own: HOME and the XDG dirs under a temp
// dir r, as on a usual host (~/.config, ~/.cache, ~/.local/share).
func placeHost(t *testing.T) (r, home string) {
	t.Helper()
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(r, "home")
	for _, d := range []string{"src/app", "src/b", "src/app2", ".ssh", ".config/vmchamp/projects", ".cache", ".local/share/vmchamp/home/k"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	return r, home
}

func TestCheckPlace(t *testing.T) {
	r, home := placeHost(t)
	src := filepath.Join(home, "src")
	app := filepath.Join(src, "app")
	os.Symlink(filepath.Join(src, "b", "in"), filepath.Join(src, "link"))
	os.MkdirAll(filepath.Join(src, "b", "in"), 0o700)
	os.MkdirAll(filepath.Join(app, "sub"), 0o700)
	for _, c := range []struct {
		name   string
		dir    string
		others []Other
		want   string // in the error; "" no error
	}{
		{"alone", app, nil, ""},
		{"siblings", app, []Other{{filepath.Join(src, "b"), "b", false}, {filepath.Join(src, "app2"), "app2", false}}, ""},
		{"same dir is no other", app, []Other{{app, "app", false}}, ""},
		{"root dir", "/", nil, "is the root directory"},
		{"home", home, nil, "holds your home"},
		{"above home", r, nil, "holds your home"},
		{"config dir", filepath.Join(home, ".config/vmchamp/projects"), nil, "a directory of vmchamp or ssh"},
		{"in a machine's home", filepath.Join(home, ".local/share/vmchamp/home/k"), nil, "a directory of vmchamp or ssh"},
		{"cache", filepath.Join(home, ".cache"), nil, "where a machine writes"},
		{"ssh", filepath.Join(home, ".ssh"), nil, "a directory of vmchamp or ssh"},
		{"holds the config", filepath.Join(home, ".config"), nil, "where a machine writes"},
		{"in another project", app, []Other{{src, "outer", false}}, "lies in " + src + ", the project directory of the machine outer: nested projects are not allowed: remove that machine (vmchamp rm -m outer)"},
		// Settings, no machine yet: nested all the same.
		{"in a project with settings only", app, []Other{{src, "outer", true}}, "the project directory of outer (settings, no machine yet): nested projects are not allowed: remove its settings (vmchamp rm -m " + src + ")"},
		{"holds a project with settings only", app, []Other{{filepath.Join(app, "sub"), "inner", true}}, "holds " + filepath.Join(app, "sub") + ", the project directory of inner (settings, no machine yet)"},
		{"holds another project", app, []Other{{filepath.Join(app, "sub"), "inner", false}}, "holds " + filepath.Join(app, "sub") + ", the project directory of the machine inner: nested"},
		{"another project gone, was inside", app, []Other{{filepath.Join(app, "gone"), "gone", false}}, "nested projects are not allowed"},
		// HF-1: a link on the way into another machine's tree, which
		// that machine can point anywhere.
		{"through a link into another project", filepath.Join(src, "link"), []Other{{filepath.Join(src, "b"), "b", false}}, "the machine b: nested"},
	} {
		err := CheckPlace(&Project{Dir: c.dir, Name: "x"}, c.others)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	// A scratch machine: no dir, only the files.
	if err := CheckPlace(Scratch("tmp"), []Other{{app, "app", false}}); err != nil {
		t.Errorf("scratch: %v", err)
	}
}

// vmchamp's files reached through a tree a machine writes (HF-2,
// NETD-6): also when the resolved path lies outside it.
func TestCheckPlaceHostFiles(t *testing.T) {
	_, home := placeHost(t)
	app := filepath.Join(home, "src", "app")
	dots := filepath.Join(home, "src", "b")
	outside := t.TempDir()
	cases := []struct {
		name   string
		setup  func()
		others []string // names of other projects in ~/src
		want   string
	}{
		{"config dir linked into another project", func() {
			os.MkdirAll(filepath.Join(dots, "vmchamp"), 0o700)
			os.Rename(filepath.Join(home, ".config"), filepath.Join(home, ".config.old"))
			os.Symlink(dots, filepath.Join(home, ".config"))
		}, []string{"b"}, "/home/src/b/vmchamp, which lies in the project directory "},
		// NETD-6: the path passes a link in the project; what it points
		// to lies outside, so the resolved path alone looks fine.
		{"config through a link in the project", func() {
			os.Symlink(outside, filepath.Join(app, "cfg"))
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(app, "cfg"))
		}, nil, "/home/src/app/cfg, which lies in the project directory"},
		{"a feature linked into the project", func() {
			feat := filepath.Join(home, ".config", "vmchamp", "features")
			os.MkdirAll(feat, 0o700)
			os.Symlink(filepath.Join(app, "f.toml"), filepath.Join(feat, "f.toml"))
		}, nil, "is reached through "},
		{"a template linked into the project", func() {
			tpl := filepath.Join(home, ".config", "vmchamp", "templates")
			os.MkdirAll(tpl, 0o700)
			os.Symlink(filepath.Join(app, "t.toml"), filepath.Join(tpl, "t.toml"))
		}, nil, "is reached through "},
		{"groups in a machine's home", func() {
			os.Symlink(filepath.Join(home, ".local/share/vmchamp/home/k/g"), filepath.Join(home, ".config", "vmchamp", "groups"))
		}, nil, "the home of a machine on the host"},
		{"ssh config in the project", func() {
			os.Symlink(filepath.Join(app, "sshconf"), filepath.Join(home, ".ssh", "config"))
		}, nil, "lies in the project directory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, home = placeHost(t)
			app = filepath.Join(home, "src", "app")
			dots = filepath.Join(home, "src", "b")
			var others []Other
			for _, o := range c.others {
				others = append(others, Other{Dir: filepath.Join(home, "src", o), Name: o})
			}
			if err := CheckPlace(&Project{Dir: app, Name: "app"}, others); err != nil {
				t.Fatalf("before: %v", err)
			}
			c.setup()
			err := CheckPlace(&Project{Dir: app, Name: "app"}, others)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
}

func TestLookups(t *testing.T) {
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(r, "a", "b"), 0o700)
	os.MkdirAll(filepath.Join(r, "t"), 0o700)
	os.Symlink("../t", filepath.Join(r, "a", "rel"))
	os.Symlink(filepath.Join(r, "a", "rel"), filepath.Join(r, "abs"))
	got, final, err := lookups(filepath.Join(r, "abs", "x", "y"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		filepath.Join(r, "abs"), filepath.Join(r, "a"), filepath.Join(r, "a", "rel"),
		filepath.Join(r, "t"), filepath.Join(r, "t", "x"), filepath.Join(r, "t", "x", "y"),
	} {
		if !slices.Contains(got, want) {
			t.Errorf("lookups: %s missing in %q", want, got)
		}
	}
	if want := filepath.Join(r, "t", "x", "y"); final != want {
		t.Errorf("final %s, want %s", final, want)
	}
	os.Symlink("loop", filepath.Join(r, "loop"))
	if _, _, err := lookups(filepath.Join(r, "loop", "x")); err == nil {
		t.Error("a symlink loop: no error")
	}
}
