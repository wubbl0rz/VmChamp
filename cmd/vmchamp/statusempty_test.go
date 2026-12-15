package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// statusOut runs status in-process on the fake backends, without host
// checks, and returns its plain output.
func statusOut(t *testing.T, args ...string) string {
	t.Helper()
	fakeBackends(t, 0)
	defer func(s []func(*check.Env) check.Section) { statusSections = s }(statusSections)
	statusSections = nil
	out, err := plainOut(t, func() error { return status(context.Background(), args) })
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// A folder with neither settings nor a machine: only that and one hint;
// --verbose adds only the files there are.
func TestStatusEmpty(t *testing.T) {
	p := isolatedProject(t)
	want := p.Name + "  no machine yet\n\nhint: vmchamp setup -m " + shellWord(p.Dir) + ", or vmchamp start -m " + shellWord(p.Dir) + "\n"
	if out := statusOut(t, "-m", p.Dir); strings.TrimSpace(out) != strings.TrimSpace(want) {
		t.Errorf("plain:\n%s\nwant:\n%s", out, want)
	}

	// The cache and a builder log exist, nothing of the project.
	cache, _ := project.CacheDir()
	builder := filepath.Join(cache, "vm", "vmchamp-builder", "console.log")
	os.MkdirAll(filepath.Dir(builder), 0o755)
	if err := os.WriteFile(builder, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := statusOut(t, "--verbose", "-m", p.Dir)
	if !strings.HasPrefix(out, p.Name+"  no machine yet\n\nfiles\n    dir ") {
		t.Errorf("no files block right after the header:\n%s", out)
	}
	if !strings.HasSuffix(strings.TrimSpace(out)+"\n", "    the project files are made at its first start\n\n"+want[len(p.Name+"  no machine yet\n\n"):]) {
		t.Errorf("not the files note and one hint at the end:\n%s", out)
	}
	for _, bad := range []string{"(none yet)", "no settings", "ssh ", "forwards", "usage", "image", "settings ", "home ", "lock ", "build.log"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q in:\n%s", bad, out)
		}
	}
	for _, line := range []string{"    logs        builder ", builder, "    cache       " + cache + " ("} {
		if !strings.Contains(out, line) {
			t.Errorf("no %q in:\n%s", line, out)
		}
	}
	if n := strings.Count(out, "hint:"); n != 1 {
		t.Errorf("%d hints:\n%s", n, out)
	}
}

// A project with settings but no machine is not empty: its settings and
// the start hint, as before.
func TestStatusSettingsNoMachine(t *testing.T) {
	p := isolatedProject(t)
	path, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("backend = \"container\"\ncpus = 1\nmemory = 512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := statusOut(t, "-m", p.Dir)
	wantSaid(t, "settings", out, p.Name+"  no machine · container", "    network     ", "hint: no machine yet\n  vmchamp start -m ")
	out = statusOut(t, "--verbose", "-m", p.Dir)
	wantSaid(t, "settings --verbose", out, "    ssh         -", "    settings    "+path+"\n", "(none yet)")
}
