package main

import (
	"errors"
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// rm asks in one line: the name, scratch or another directory's, how the
// machine is, and the home or what stays.
func TestRmQuestion(t *testing.T) {
	home, _ := os.UserHomeDir()
	running := &engine.Machine{State: "running"}
	stopped := &engine.Machine{State: "exited"}
	app := &project.Project{Dir: home + "/src/app", Name: "app"}
	tmp := project.Scratch("tmp-k3x9")
	scr := project.Scratch("scratch-5826")
	for _, c := range []struct {
		p           *project.Project
		m           *engine.Machine
		home, other bool
		want        string
	}{
		{app, stopped, true, false, "Remove app (stopped, home too)?"},
		{app, running, true, false, "Remove app (running: sessions end, home too)?"},
		{app, stopped, false, false, "Remove app (stopped, only /work stays)?"},
		{app, running, false, false, "Remove app (running: sessions end, only /work stays)?"},
		{app, stopped, true, true, "Remove app in ~/src/app (stopped, home too)?"},
		{app, nil, true, false, "Remove app (its home)?"},
		{app, nil, false, true, "Remove app in ~/src/app?"},
		{tmp, stopped, false, false, "Remove scratch tmp-k3x9 (stopped, nothing stays)?"},
		{tmp, running, true, false, "Remove scratch tmp-k3x9 (running: sessions end, home too)?"},
		{scr, stopped, true, false, "Remove scratch-5826 (stopped, home too)?"},
	} {
		if got := rmQuestion(c.p, c.m, c.home, c.other); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}

// rm's result line names what it freed, with sizes where it measured them.
func TestResultSizes(t *testing.T) {
	p := project.Scratch("scratch-5826")
	removed := []string{
		p.Name + sizeOf(1503238553, nil),
		"settings",
		"home" + sizeOf(12<<20, nil),
		counted(1, "unused vm base disk") + sizeOf(536<<20, nil),
		counted(2, "unused vm tool bundle") + sizeOf(3<<30, nil),
	}
	want := "removed scratch-5826 (1.4 GiB), settings, home (12.0 MiB), unused vm base disk (536 MiB), 2 unused vm tool bundles (3.0 GiB)"
	if got := result(p, removed, ""); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := sizeOf(5, errors.New("no")); got != "" {
		t.Errorf("a failed measurement shows %q, want no size", got)
	}
}

// tildeWord: the home as ~, unquoted, the rest one shell word.
func TestTildeWord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{
		home:                     "~",
		home + "/.local/share/x": "~/.local/share/x",
		home + "/a b":            "~/'a b'",
		"/srv/x":                 "/srv/x",
		"/srv/it's":              `'/srv/it'\''s'`,
	} {
		if got := tildeWord(in); got != want {
			t.Errorf("tildeWord(%q) = %q, want %q", in, got, want)
		}
	}
}
