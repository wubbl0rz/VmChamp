package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// savedSettingsOf is p's saved settings, nil if none.
func savedSettingsOf(t *testing.T, p *project.Project) *settings.Settings {
	t.Helper()
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	s, err := settings.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Without a terminal a new machine gets its first settings from start's
// and scratch's KEY=VALUE or -y (the proposal); with neither the error
// names both. KEY=VALUE for a machine that has settings names setup.
func TestFirstSettingsNoTerminal(t *testing.T) {
	e := fakeProject(t) // no terminal; e.p has settings (network all)

	// scratch: KEY=VALUE, then -y.
	out := e.run(t, scratch, "-m", "try", "-d", "network=internet")
	wantSaid(t, "scratch KEY=VALUE", out, "try  settings saved", "try  ready in ")
	if s := savedSettingsOf(t, project.Scratch("try")); s == nil || s.Network != "internet" {
		t.Errorf("scratch KEY=VALUE: %+v", s)
	}
	e.run(t, scratch, "-m", "yes1", "-d", "-y")
	if s := savedSettingsOf(t, project.Scratch("yes1")); s == nil || s.Network == "" {
		t.Errorf("scratch -y: %+v", s)
	}
	// Neither: the error names -y and KEY=VALUE; nothing saved.
	_, err := plainOut(t, func() error { return scratch(e.ctx, []string{"-m", "none1", "-d"}) })
	if err == nil || !strings.Contains(err.Error(), "none1 has no settings yet and no terminal to ask them: vmchamp scratch -m none1 -d -y, or KEY=VALUE (vmchamp setup --help lists them)") {
		t.Errorf("scratch, neither: %v", err)
	}
	if s := savedSettingsOf(t, project.Scratch("none1")); s != nil {
		t.Errorf("scratch, neither: saved %+v", s)
	}
	// MODE-until-stop is for a running machine: refused, nothing saved.
	_, err = plainOut(t, func() error { return scratch(e.ctx, []string{"-m", "until1", "-d", "network=internet-until-stop"}) })
	if err == nil || !strings.Contains(err.Error(), "network=internet-until-stop is for a running machine; a new one: network=internet") {
		t.Errorf("scratch, until-stop: %v", err)
	}
	if s := savedSettingsOf(t, project.Scratch("until1")); s != nil {
		t.Errorf("scratch, until-stop: saved %+v", s)
	}

	// start in a new project directory: the same.
	newDir := func(name string) string {
		d := filepath.Join(filepath.Dir(e.p.Dir), name)
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	kv := newDir("kvapp")
	e.run(t, start, "-d", "-m", kv, "network=internet")
	if s := savedSettingsOf(t, project.At(kv)); s == nil || s.Network != "internet" {
		t.Errorf("start KEY=VALUE: %+v", s)
	}
	yes := newDir("yesapp")
	e.run(t, start, "-d", "-y", "-m", yes)
	if s := savedSettingsOf(t, project.At(yes)); s == nil {
		t.Error("start -y: nothing saved")
	}
	none := newDir("noneapp")
	_, err = plainOut(t, func() error { return start(e.ctx, []string{"-d", "-m", none}) })
	if err == nil || !strings.Contains(err.Error(), "noneapp has no settings yet and no terminal to ask them: vmchamp start -m "+none+" -d -y, or KEY=VALUE") {
		t.Errorf("start, neither: %v", err)
	}
	if s := savedSettingsOf(t, project.At(none)); s != nil {
		t.Errorf("start, neither: saved %+v", s)
	}

	// KEY=VALUE for a machine that has settings: setup changes them.
	_, err = plainOut(t, func() error { return start(e.ctx, []string{"-d", "-m", e.p.Dir, "network=internet"}) })
	if err == nil || !strings.Contains(err.Error(), e.p.Name+" has settings already, KEY=VALUE sets only those of a new machine: vmchamp setup -m "+e.p.Dir+" network=internet changes them") {
		t.Errorf("start, saved: %v", err)
	}
	if s := savedSettingsOf(t, e.p); s == nil || s.Network != "all" {
		t.Errorf("start, saved: changed %+v", s)
	}
	_, err = plainOut(t, func() error { return scratch(e.ctx, []string{"-m", "try", "-d", "network=all"}) })
	if err == nil || !strings.Contains(err.Error(), "vmchamp setup -m try network=all changes them") {
		t.Errorf("scratch, saved: %v", err)
	}
	if s := savedSettingsOf(t, project.Scratch("try")); s == nil || s.Network != "internet" {
		t.Errorf("scratch, saved: changed %+v", s)
	}
}

// start and scratch check KEY=VALUE as setup does: an unknown key is a
// usage error before anything else.
func TestStartPairsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"scratch", "-m", "try", "-d", "nokey=1"},
		{"start", "-d", "nokey=1"},
	} {
		_, stderr, code := runMain(t, args...)
		if code != 2 || !strings.Contains(stderr, `unknown key "nokey"`) {
			t.Errorf("%q: %d %q", args, code, stderr)
		}
	}
	if _, stderr, code := runMain(t, "start", "-d", "network=all", "network=internet"); code != 2 || !strings.Contains(stderr, "network is given twice") {
		t.Errorf("twice: %d %q", code, stderr)
	}
}

// start and scratch complete setup's keys only for a new machine, and
// their own options.
func TestStartCompleteKV(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	comp := func(scratch bool, words ...string) string {
		var b strings.Builder
		startComplete(scratch)(t.Context(), &b, words)
		return b.String()
	}
	if got := comp(false, "net"); !strings.Contains(got, "network=") {
		t.Errorf("start, new: %q", got)
	}
	if got := comp(false, "network="); !strings.Contains(got, "network=internet") {
		t.Errorf("start, new, value: %q", got)
	}
	if got := comp(true, "-m", "fresh", "dis"); !strings.Contains(got, "distro=") {
		t.Errorf("scratch, new: %q", got)
	}
	if got := comp(true, "--"); !strings.Contains(got, "--detach") || !strings.Contains(got, "--yes") || strings.Contains(got, "network=") {
		t.Errorf("scratch, options: %q", got)
	}
	// After --: the command of the machine, nothing of vmchamp.
	for _, words := range [][]string{{"--", ""}, {"--", "-"}, {"-m", "fresh", "--", "make", "-m", ""}, {"--", "net"}} {
		if got := comp(false, words...); got != "" {
			t.Errorf("start %q: %q", words, got)
		}
	}
	// Saved settings: no keys (setup changes them).
	path, _ := p.SettingsFile()
	if err := (&settings.Settings{Backend: engine.BackendContainer, Network: engine.NetAll}).Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	if got := comp(false, "net"); got != "" {
		t.Errorf("start, saved: %q", got)
	}
	tp := project.Scratch("old")
	path, _ = tp.SettingsFile()
	if err := (&settings.Settings{Backend: engine.BackendContainer, Network: engine.NetAll}).Save(path, "the scratch machine old"); err != nil {
		t.Fatal(err)
	}
	if got := comp(true, "-m", "old", "net"); got != "" {
		t.Errorf("scratch, saved: %q", got)
	}
}
