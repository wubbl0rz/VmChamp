package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// relinkSetup is moveSetup with the project app moved by a plain mv to
// <src>/renamed (the current directory of move --relink), and a second
// orphan, other; $HOME is the one above src. It returns app at its old
// place and the new directory.
func relinkSetup(t *testing.T) (*project.Project, string) {
	t.Helper()
	p, src := moveSetup(t)
	t.Setenv("HOME", filepath.Dir(src))
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/other"), Name: "other"})
	old := mayOnlyLookGone
	t.Cleanup(func() { mayOnlyLookGone = old })
	mayOnlyLookGone = func(string) string { return "" }
	cwd := filepath.Join(src, "renamed")
	if err := os.Rename(p.Dir, cwd); err != nil {
		t.Fatal(err)
	}
	return p, cwd
}

// answers is an ask that gives as in turn, recording the questions.
func answers(asked *[]string, as ...string) func(q string) (string, error) {
	return func(q string) (string, error) {
		*asked = append(*asked, q)
		a := as[0]
		as = as[1:]
		return a, nil
	}
}

// relinkTo is what relinkCmd does in cwd, with f's machine and
// questions: the orphan chosen (relinkChoose), then moveProject.
func relinkTo(t *testing.T, f *fakeMove, ask func(string) (string, error), cwd, name string) (*project.Project, error) {
	t.Helper()
	old, err := relinkChoose(&f.out, f.interactive, ask, cwd, name)
	if err != nil || old == nil {
		return nil, err
	}
	return moveProject(context.Background(), f.env(), old, cwd, false)
}

// In a terminal, without NAME: the orphans listed, numbered (name,
// backend, last start, where it was), one picked by number after an
// answer that is none of them; the current directory then has app's
// settings (saying it), rules, home and build log, and its name.
func TestRelinkPick(t *testing.T) {
	p, cwd := relinkSetup(t)
	var asked []string
	f := &fakeMove{interactive: true}
	to, err := relinkTo(t, f, answers(&asked, "7", "1"), cwd, "")
	if err != nil || to == nil {
		t.Fatalf("relink: %v %v\n%s", to, err, f.out.String())
	}
	out := f.out.String()
	for _, want := range []string{
		"2 projects lost their directory:\n",
		"     name   backend    last start  was at\n",
		"  1  app    container  just now    ~/src/old/app\n",
		"  2  other  container  -           ~/src/gone/other\n",
		"a number from 1 to 2, a name of the list, or none",
		"moved app to " + cwd + " · settings, rules, home, build log",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "Take which one over here, in "+cwd+"?") {
		t.Errorf("asked %q", asked)
	}
	if to.Dir != cwd || to.Name != "app" || !slices.Equal(keyedThere(to), allKeyed) || keyedThere(p) != nil {
		t.Errorf("to %+v, there %v, left %v", to, keyedThere(to), keyedThere(p))
	}
	conf, _ := to.SettingsFile()
	if b, _ := os.ReadFile(conf); !strings.HasPrefix(string(b), "# vmchamp setup for "+cwd+";") {
		t.Errorf("settings:\n%s", b)
	}
	if q, _ := withSavedName(project.At(cwd)); q.Name != "app" {
		t.Errorf("start would name it %s", q.Name)
	}
	// It is a project now: --relink again refuses, the other orphan
	// stays one.
	if _, err := relinkChoose(&f.out, true, nil, cwd, "other"); err == nil || !strings.Contains(err.Error(), cwd+" is a project already (app)") {
		t.Errorf("again: %v", err)
	}
	if gone := goneProjects(""); len(gone) != 1 || gone[0].name != "other" {
		t.Errorf("orphans now %v", gone)
	}

	// none: nothing taken over, said so.
	_, src := moveSetup(t)
	other := filepath.Join(src, "x")
	os.MkdirAll(other, 0o755)
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/y"), Name: "y"})
	f = &fakeMove{interactive: true}
	if to, err := relinkTo(t, f, answers(&asked, "none"), other, ""); to != nil || err != nil || !strings.HasSuffix(f.out.String(), "nothing taken over\n") {
		t.Errorf("none: %v %v %q", to, err, f.out.String())
	}
}

// move --relink NAME: no question, also without a terminal; a stopped
// machine is removed as move removes it (asked, else --yes).
func TestRelinkName(t *testing.T) {
	p, cwd := relinkSetup(t)
	f := &fakeMove{}
	to, err := relinkTo(t, f, nil, cwd, "app")
	if err != nil || to == nil || to.Dir != cwd || !slices.Equal(keyedThere(to), allKeyed) || keyedThere(p) != nil || len(f.asked) > 0 {
		t.Fatalf("relink app: %+v %v, there %v, asked %v", to, err, keyedThere(to), f.asked)
	}

	// With a stopped machine, no terminal: refused naming --yes,
	// nothing moved.
	_, src := moveSetup(t)
	cwd = filepath.Join(src, "new")
	os.MkdirAll(cwd, 0o755)
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/m"), Name: "m"})
	f = &fakeMove{m: &engine.Machine{Name: "vmchamp-m", State: "exited"}}
	if _, err := relinkTo(t, f, nil, cwd, "m"); err == nil || !strings.Contains(err.Error(), "no terminal to ask") || f.removed > 0 {
		t.Errorf("stopped machine, no terminal: %v, removed %d", err, f.removed)
	}
	if hasSettings(project.At(cwd)) {
		t.Error("taken over anyway")
	}
}

// The refusals: no NAME without a terminal (the error lists the
// orphans and names NAME), a NAME that is no orphan, none at all.
func TestRelinkRefusals(t *testing.T) {
	_, cwd := relinkSetup(t)
	src := filepath.Dir(cwd)
	_, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "")
	if err == nil || ui.Plain(err.Error()) != "move --relink would ask: 2 projects lost their directory: which one to take over in "+cwd+
		"? · no terminal to answer: pass its NAME (vmchamp move --relink NAME), one of app (was at ~/src/old/app), other (was at ~/src/gone/other)" {
		t.Errorf("no terminal: %v", err)
	}
	there := filepath.Join(src, "there")
	os.MkdirAll(there, 0o755)
	saveAs(t, &project.Project{Dir: there, Name: "there"})
	if _, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "there"); err == nil ||
		!strings.Contains(ui.Plain(err.Error()), "there is at "+there+", which is there: --relink takes over only a project whose directory is gone; vmchamp move there NEWDIR moves it") {
		t.Errorf("not an orphan: %v", err)
	}
	if _, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "nope"); err == nil ||
		err.Error() != "nope is no project whose directory is gone; these are: app (was at ~/src/old/app), other (was at ~/src/gone/other)" {
		t.Errorf("unknown: %v", err)
	}
	// The current directory a project already.
	saveAs(t, &project.Project{Dir: cwd, Name: "mine"})
	if _, err := relinkChoose(&bytes.Buffer{}, true, nil, cwd, "app"); err == nil || !strings.Contains(err.Error(), cwd+" is a project already (mine)") {
		t.Errorf("cwd a project: %v", err)
	}
	// No orphans.
	_, src = moveSetup(t)
	if _, err := relinkChoose(&bytes.Buffer{}, true, nil, filepath.Join(src, "x"), ""); err == nil || !strings.Contains(err.Error(), "no project lost its directory") {
		t.Errorf("none: %v", err)
	}
}

// start in a directory without settings takes nothing over, not even
// with --yes and a project whose directory is gone and had this one's
// name (what start's takeover took over before move --relink): it says
// nothing of it and needs settings; the orphan keeps its files.
func TestStartTakesNothingOver(t *testing.T) {
	e := fakeProject(t)
	root := filepath.Dir(e.p.Dir)
	old := project.At(filepath.Join(root, "gone/newapp"))
	saveAs(t, old)
	dir := filepath.Join(root, "newapp")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	spoke := func(out string, err error) bool {
		return strings.Contains(out, "gone") || strings.Contains(out, "relink") || err != nil && strings.Contains(err.Error(), "gone")
	}
	// No terminal, --yes: setup's error, nothing taken over.
	out, err := plainOut(t, func() error { return start(e.ctx, []string{"--detach", "--yes", dir}) })
	if err == nil || !strings.Contains(err.Error(), "setup needs a terminal, or settings") || spoke(out, err) {
		t.Errorf("no terminal: %v\n%s", err, out)
	}
	if hasSettings(project.At(dir)) || !hasSettings(old) {
		t.Fatalf("no terminal: taken over\n%s", out)
	}
	// A terminal (its answers empty: the defaults): setup's form, a new
	// project of its own name; the orphan stays as it was.
	fakeTerminal(t, true)
	out, err = plainOut(t, func() error { return start(e.ctx, []string{"--detach", dir}) })
	if err != nil || spoke(out, err) {
		t.Errorf("terminal: %v\n%s", err, out)
	}
	if p, _ := withSavedName(project.At(dir)); p.Name == "newapp" || !hasSettings(old) || len(goneProjects("")) != 1 {
		t.Errorf("terminal: taken over (%s)\n%s", p.Name, out)
	}
}

// vmchamp move without arguments: the usage error, and the line that
// names move --relink only when projects lost their directory; --relink
// with two arguments is a usage error.
func TestMoveNoArgsOrphans(t *testing.T) {
	_, src := moveSetup(t)
	t.Setenv("HOME", filepath.Dir(src))
	_, stderr, code := runMain(t, "move")
	if code != 2 || !strings.Contains(stderr, "want the project and its new directory") || strings.Contains(stderr, "lost") {
		t.Errorf("no orphans: %d %q", code, stderr)
	}
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/a"), Name: "a"})
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/b"), Name: "b"})
	_, stderr, code = runMain(t, "move")
	if code != 2 || !strings.HasSuffix(stderr, "\n2 projects lost their directory: vmchamp move --relink\n") {
		t.Errorf("orphans: %d %q", code, stderr)
	}
	// One argument: the usage error alone.
	if _, stderr, code = runMain(t, "move", "a"); code != 2 || strings.Contains(stderr, "lost") {
		t.Errorf("one argument: %d %q", code, stderr)
	}
	if _, stderr, code = runMain(t, "move", "--relink", "a", "b"); code != 2 || !strings.Contains(stderr, "--relink takes one NAME at most") {
		t.Errorf("--relink a b: %d %q", code, stderr)
	}
}

// Completion: move --relink offers the orphans; move - its options,
// --relink among them.
func TestMoveComplete(t *testing.T) {
	relinkSetup(t)
	words := func(ws ...string) []string {
		var b strings.Builder
		moveComplete(context.Background(), &b, ws)
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if w, _, _ := strings.Cut(l, "\t"); w != "" {
				out = append(out, w)
			}
		}
		return out
	}
	if got := words("--relink", ""); !slices.Equal(got, []string{"app", "other"}) {
		t.Errorf("--relink: %q", got)
	}
	if got := words("--relink", "o"); !slices.Equal(got, []string{"other"}) {
		t.Errorf("--relink o: %q", got)
	}
	if got := words("--relink", "app", ""); len(got) > 0 {
		t.Errorf("--relink app: %q", got)
	}
	if got := words("--"); !slices.Equal(got, []string{"--relink", "--yes", "--help"}) {
		t.Errorf("--: %q", got)
	}
}
