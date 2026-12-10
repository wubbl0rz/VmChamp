package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// A ":" in a mounted dir is a clear error before any build, not an odd
// engine error.
func TestCheckMountable(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, c := range []struct {
		dir   string
		clone bool
		want  string
	}{
		{"/src/app", false, ""},
		{"/src/a:b", false, `the project directory /src/a:b has a ":"`},
		{"/src/a:b", true, ""}, // cloned: not mounted
	} {
		err := checkMountable(&project.Project{Dir: c.dir, Name: "app"}, c.clone)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s clone %v: %v, want %q", c.dir, c.clone, err, c.want)
		}
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir()+"/x:y")
	if err := checkMountable(&project.Project{Dir: "/src/app", Name: "app"}, false); err == nil || !strings.Contains(err.Error(), "the machine's home") {
		t.Errorf("home with a colon: %v", err)
	}
}

// Projects with settings but no machine count for nesting both ways;
// settings naming another dir, or a gone dir, count for nothing.
func TestSavedProjectsNested(t *testing.T) {
	root := pathsEnv(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	src, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outer, inner, other := filepath.Join(src, "outer"), filepath.Join(src, "outer", "inner"), filepath.Join(src, "other")
	for _, d := range []string{inner, other} {
		os.MkdirAll(d, 0o755)
	}
	save := func(dir, comment string) string {
		t.Helper()
		path, err := project.At(dir).SettingsFile()
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(path), 0o700)
		s := settings.Defaults(settings.DetectHost())
		if err := s.Save(path, comment); err != nil {
			t.Fatal(err)
		}
		return path
	}
	save(outer, outer)
	check := func(dir string) error {
		p := project.At(dir)
		return project.CheckPlace(p, savedProjects(p, nil))
	}
	if err := check(inner); err == nil || !strings.Contains(err.Error(), "lies in "+outer+", the project directory of outer (settings, no machine yet): nested projects are not allowed: remove its settings (vmchamp rm -m "+outer+")") {
		t.Errorf("a project in one with settings only: %v", err)
	}
	// The other way round: the inner one has settings, the outer starts.
	os.Remove(must(project.At(outer).SettingsFile()))
	save(inner, inner)
	if err := check(outer); err == nil || !strings.Contains(err.Error(), "holds "+inner+", the project directory of inner (settings, no machine yet)") {
		t.Errorf("a project holding one with settings only: %v", err)
	}
	if err := check(other); err != nil {
		t.Errorf("a sibling: %v", err)
	}
	if err := check(inner); err != nil {
		t.Errorf("itself: %v", err)
	}
	// A first line that names another dir than the file's own: nothing.
	os.Remove(must(project.At(inner).SettingsFile()))
	os.Rename(save(other, inner), must(project.At(other).SettingsFile()))
	if got := savedProjects(project.At(outer), nil); len(got) != 0 {
		t.Errorf("settings naming another dir: %+v", got)
	}
	// Gone: a leftover, not counted.
	save(inner, inner)
	os.RemoveAll(inner)
	if got := savedProjects(project.At(outer), nil); len(got) != 0 {
		t.Errorf("a gone dir: %+v", got)
	}
}

func must(v string, err error) string {
	if err != nil {
		panic(err)
	}
	return v
}
