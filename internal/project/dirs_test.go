package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestDirsVMChampDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/config")
	t.Setenv("XDG_CACHE_HOME", "/x/cache")
	t.Setenv("XDG_DATA_HOME", "/x/data")
	t.Setenv(DirEnv, "/v/d/")
	p := &Project{Name: "demo", Dir: "/src/demo"}
	for _, c := range []struct {
		name string
		f    func() (string, error)
		want string
	}{
		{"ConfigDir", ConfigDir, "/v/d/config"},
		{"CacheDir", CacheDir, "/v/d/cache"},
		{"DataDir", DataDir, "/v/d/data"},
		{"ConfigFile", ConfigFile, "/v/d/config/config.toml"},
		{"FeaturesDir", FeaturesDir, "/v/d/config/features"},
		{"GroupsFile", GroupsFile, "/v/d/config/groups"},
		{"SettingsDir", SettingsDir, "/v/d/config/projects"},
		{"HomesDir", HomesDir, "/v/d/data/home"},
		{"KeysDir", KeysDir, "/v/d/data/keys"},
		{"ProjectsCacheDir", ProjectsCacheDir, "/v/d/cache/projects"},
		{"HomeDir", p.HomeDir, "/v/d/data/home/" + p.key()},
		{"SettingsFile", p.SettingsFile, "/v/d/config/projects/" + p.key() + ".toml"},
		{"RulesFile", p.RulesFile, "/v/d/config/projects/" + p.key() + ".rules"},
		{"BlockedFile", p.BlockedFile, "/v/d/config/projects/" + p.key() + ".blocked"},
		{"BuildLogFile", p.BuildLogFile, "/v/d/cache/projects/" + p.key() + ".build.log"},
	} {
		got, err := c.f()
		if err != nil || got != c.want {
			t.Errorf("%s = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	// What netd derives from the rules path stays beside it.
	rules, _ := p.RulesFile()
	if got := GroupsFileOfRules(rules); got != "/v/d/config/groups" {
		t.Errorf("GroupsFileOfRules = %q", got)
	}
	if got := FeaturesDirOfRules(rules); got != "/v/d/config/features" {
		t.Errorf("FeaturesDirOfRules = %q", got)
	}
	if got, want := SettingsOfRules(rules), "/v/d/config/projects/"+p.key()+".toml"; got != want {
		t.Errorf("SettingsOfRules = %q, want %q", got, want)
	}
}

func TestDirsXDG(t *testing.T) {
	t.Setenv(DirEnv, "")
	t.Setenv("XDG_CONFIG_HOME", "/x/config")
	t.Setenv("XDG_CACHE_HOME", "/x/cache")
	t.Setenv("XDG_DATA_HOME", "/x/data")
	for _, c := range []struct {
		name string
		f    func() (string, error)
		want string
	}{
		{"ConfigDir", ConfigDir, "/x/config/vmchamp"},
		{"CacheDir", CacheDir, "/x/cache/vmchamp"},
		{"DataDir", DataDir, "/x/data/vmchamp"},
		{"KeysDir", KeysDir, "/x/data/vmchamp/keys"},
		{"ProjectsCacheDir", ProjectsCacheDir, "/x/cache/vmchamp/projects"},
	} {
		got, err := c.f()
		if err != nil || got != c.want {
			t.Errorf("%s = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	// Neither set: under HOME.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/h")
	if got, _ := ConfigDir(); got != "/h/.config/vmchamp" {
		t.Errorf("ConfigDir = %q", got)
	}
	if got, _ := DataDir(); got != "/h/.local/share/vmchamp" {
		t.Errorf("DataDir = %q", got)
	}
	want := "/h/.cache/vmchamp"
	if runtime.GOOS == "darwin" {
		want = "/h/Library/Caches/vmchamp"
	}
	if got, _ := CacheDir(); got != want {
		t.Errorf("CacheDir = %q, want %q", got, want)
	}
	if got := CacheHash("/h", want); got != "" {
		t.Errorf("CacheHash of the default = %q", got)
	}
	// The other OS's default is a cache dir of its own.
	other := "/h/Library/Caches/vmchamp"
	if runtime.GOOS == "darwin" {
		other = "/h/.cache/vmchamp"
	}
	if CacheHash("/h", other) == "" {
		t.Errorf("CacheHash(%s) is the default's", other)
	}
	// Relative: refused, as Go does on Linux.
	t.Setenv("XDG_CACHE_HOME", "rel")
	if got, err := CacheDir(); err == nil {
		t.Errorf("relative XDG_CACHE_HOME: %q", got)
	}
}

func TestDirsRelative(t *testing.T) {
	t.Setenv(DirEnv, "rel/dir")
	p := &Project{Name: "demo", Dir: "/src/demo"}
	for name, f := range map[string]func() (string, error){
		"ConfigDir": ConfigDir, "CacheDir": CacheDir, "DataDir": DataDir,
		"RulesFile": p.RulesFile, "BuildLogFile": p.BuildLogFile, "HomeDir": p.HomeDir,
	} {
		if got, err := f(); err == nil || !strings.Contains(err.Error(), "VMCHAMP_DIR") {
			t.Errorf("%s = %q, %v; want an error naming VMCHAMP_DIR", name, got, err)
		}
	}
}

// TestDirsOnlyHere: no other source reads the XDG dirs of vmchamp's
// files, or asks Go for the user's cache or config dir: all go through
// ConfigDir, CacheDir and DataDir, else VMCHAMP_DIR would miss them.
func TestDirsOnlyHere(t *testing.T) {
	bad := regexp.MustCompile(`(Getenv|LookupEnv)\("XDG_(CONFIG|CACHE|DATA)_HOME"\)|os\.User(Cache|Config)Dir\(`)
	root := filepath.Join("..", "..")
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			// keyboard_linux.go reads the host desktop's own kxkbrc, no
			// file of vmchamp's
			if p := filepath.ToSlash(path); p == "../../internal/project/dirs.go" || p == "../../cmd/vmchamp/keyboard_linux.go" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				if bad.MatchString(line) {
					t.Errorf("%s:%d: %s: use project.ConfigDir, CacheDir or DataDir", path, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
