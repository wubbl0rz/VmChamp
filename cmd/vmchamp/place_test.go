package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// HF-5: a ":" in a dir the machine mounts is a clear error before
// anything is built, not an odd one from the engine.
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

// A mounted project's .git: the first start records what runs programs
// (a warning only if there is any), later ones and status warn of what
// is new since, once.
func TestGitNews(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	p := &project.Project{Dir: dir, Name: "app"}
	ctx := context.Background()
	var w bytes.Buffer
	warnGitNews(ctx, &w, p)
	if w.Len() != 0 {
		t.Errorf("first start, no hooks: %q", w.String())
	}
	rec, _ := p.GitSeenFile()
	if fi, err := os.Stat(rec); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("no record: %v %v", fi, err)
	}
	// The machine writes a hook through /work.
	os.WriteFile(filepath.Join(dir, ".git", "hooks", "pre-commit"), []byte("#!/bin/sh\n"), 0o755)
	msg, _, _ := gitNews(ctx, p) // status: tells, saves nothing
	if !strings.Contains(msg, "new since the last start: .git/hooks/pre-commit") {
		t.Errorf("status: %q", msg)
	}
	warnGitNews(ctx, &w, p)
	if !strings.Contains(w.String(), "app: .git has hooks or settings that git on the host runs, new since the last start: .git/hooks/pre-commit") ||
		!strings.Contains(w.String(), "ls -la "+filepath.Join(dir, ".git", "hooks")) || strings.Count(w.String(), "\n") != 1 {
		t.Errorf("start: %q", w.String())
	}
	w.Reset()
	warnGitNews(ctx, &w, p)
	if w.Len() != 0 {
		t.Errorf("start again, nothing new: %q", w.String())
	}
	// Without a record (a first start) a hook there warns.
	os.Remove(rec)
	if msg, _, _ := gitNews(ctx, p); !strings.Contains(msg, "not seen before: .git/hooks/pre-commit") {
		t.Errorf("first start with a hook: %q", msg)
	}
}

// A project that has settings but no machine yet counts for the nesting
// check (the HF-1 leftover): a project in its directory, or one holding
// it, is refused; settings whose first line names another directory
// than theirs, or a directory gone, count for nothing.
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
	if err := check(inner); err == nil || !strings.Contains(err.Error(), "lies in "+outer+", the project directory of outer (settings, no machine yet): nested projects are not allowed: remove its settings (vmchamp rm "+outer+")") {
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
	// Its own settings are no other project.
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

// must is v, failing for err.
func must(v string, err error) string {
	if err != nil {
		panic(err)
	}
	return v
}
