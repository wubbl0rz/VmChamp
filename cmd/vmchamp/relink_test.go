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

// relinkSetup moves app with a plain mv to <src>/renamed (move --relink's
// cwd) and adds a second orphan, other. It returns app at its old place and
// the new directory.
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

// answers is an ask that returns as in turn, recording the questions.
func answers(asked *[]string, as ...string) func(q string) (string, error) {
	return func(q string) (string, error) {
		*asked = append(*asked, q)
		a := as[0]
		as = as[1:]
		return a, nil
	}
}

// relinkTo does what relinkCmd does in cwd: relinkChoose, then moveProject.
func relinkTo(t *testing.T, f *fakeMove, ask func(string) (string, error), cwd, name string) (*project.Project, error) {
	t.Helper()
	old, err := relinkChoose(&f.out, f.interactive, ask, cwd, name)
	if err != nil || old == nil {
		return nil, err
	}
	return moveProject(context.Background(), f.env(), old, cwd, false)
}

// In a terminal without NAME: orphans are listed and numbered, an invalid
// answer asks again, and the picked one's settings, rules, home, build log
// and name move to the current directory.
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
		"moved app to " + tildePath(cwd) + " · settings, rules, home, build log",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "Take which one over in "+tildePath(cwd)+"?") {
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
	// Now a project: --relink again refuses; the other orphan stays one.
	if _, err := relinkChoose(&f.out, true, nil, cwd, "other"); err == nil || !strings.Contains(err.Error(), tildePath(cwd)+" is the project app already") {
		t.Errorf("again: %v", err)
	}
	if gone := goneProjects(""); len(gone) != 1 || gone[0].name != "other" {
		t.Errorf("orphans now %v", gone)
	}

	// none: nothing taken over, and it says so.
	_, src := moveSetup(t)
	other := filepath.Join(src, "x")
	os.MkdirAll(other, 0o755)
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/y"), Name: "y"})
	f = &fakeMove{interactive: true}
	if to, err := relinkTo(t, f, answers(&asked, "none"), other, ""); to != nil || err != nil || !strings.HasSuffix(f.out.String(), "nothing taken over\n") {
		t.Errorf("none: %v %v %q", to, err, f.out.String())
	}
}

// move --relink NAME: no question, also without a terminal; a stopped machine
// is removed only after asking (else --yes).
func TestRelinkName(t *testing.T) {
	p, cwd := relinkSetup(t)
	f := &fakeMove{}
	to, err := relinkTo(t, f, nil, cwd, "app")
	if err != nil || to == nil || to.Dir != cwd || !slices.Equal(keyedThere(to), allKeyed) || keyedThere(p) != nil || len(f.asked) > 0 {
		t.Fatalf("relink app: %+v %v, there %v, asked %v", to, err, keyedThere(to), f.asked)
	}

	// Stopped machine, no terminal: refused naming --yes, nothing moved.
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

// Refusals: no NAME without a terminal (the error lists the orphans), a NAME
// that is no orphan, no orphans at all.
func TestRelinkRefusals(t *testing.T) {
	_, cwd := relinkSetup(t)
	src := filepath.Dir(cwd)
	_, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "")
	if err == nil || err.Error() != "no terminal to answer: 2 projects lost their directory: which one to take over in "+tildePath(cwd)+
		"?\n  pass -m NAME, one of app (was at ~/src/old/app), other (was at ~/src/gone/other)" {
		t.Errorf("no terminal: %q", err)
	}
	there := filepath.Join(src, "there")
	os.MkdirAll(there, 0o755)
	saveAs(t, &project.Project{Dir: there, Name: "there"})
	if _, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "there"); err == nil ||
		!strings.Contains(ui.Plain(err.Error()), "there's directory "+tildePath(there)+" is still there, and --relink takes over only a project whose directory is gone: vmchamp move -m there NEWDIR") {
		t.Errorf("not an orphan: %v", err)
	}
	if _, err := relinkChoose(&bytes.Buffer{}, false, nil, cwd, "nope"); err == nil ||
		err.Error() != "nope is no project whose directory is gone; these are: app (was at ~/src/old/app), other (was at ~/src/gone/other)" {
		t.Errorf("unknown: %v", err)
	}
	saveAs(t, &project.Project{Dir: cwd, Name: "mine"})
	if _, err := relinkChoose(&bytes.Buffer{}, true, nil, cwd, "app"); err == nil || !strings.Contains(err.Error(), tildePath(cwd)+" is the project mine already") {
		t.Errorf("cwd a project: %v", err)
	}
	_, src = moveSetup(t)
	if _, err := relinkChoose(&bytes.Buffer{}, true, nil, filepath.Join(src, "x"), ""); err == nil || !strings.Contains(err.Error(), "no project lost its directory") {
		t.Errorf("none: %v", err)
	}
}

// start in a directory without settings takes nothing over, even with --yes
// and an orphan that had this directory's name; the orphan keeps its files.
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
	// No terminal: the error naming -y and KEY=VALUE, nothing taken over.
	out, err := plainOut(t, func() error { return start(e.ctx, []string{"--detach", "-m", dir}) })
	if err == nil || !strings.Contains(err.Error(), "has no settings yet and no terminal to ask them") || spoke(out, err) {
		t.Errorf("no terminal: %v\n%s", err, out)
	}
	if hasSettings(project.At(dir)) || !hasSettings(old) {
		t.Fatalf("no terminal: taken over\n%s", out)
	}
	// --yes: the proposal under a free name; the orphan stays.
	yes := filepath.Join(root, "other/newapp")
	if err := os.MkdirAll(yes, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = plainOut(t, func() error { return start(e.ctx, []string{"--detach", "--yes", "-m", yes}) })
	if err != nil || spoke(out, err) {
		t.Errorf("--yes: %v\n%s", err, out)
	}
	if p, _ := withSavedName(project.At(yes)); p.Name == "newapp" || !hasSettings(old) || len(goneProjects("")) != 1 {
		t.Errorf("--yes: taken over (%s)\n%s", p.Name, out)
	}
	// A terminal (no form under go test): the error again, nothing
	// taken over, no word of the orphan.
	fakeTerminal(t, true)
	out, err = plainOut(t, func() error { return start(e.ctx, []string{"--detach", "-m", dir}) })
	if err == nil || !strings.Contains(err.Error(), "has no settings yet and no terminal to ask them") || spoke(out, err) {
		t.Errorf("terminal: %v\n%s", err, out)
	}
	if hasSettings(project.At(dir)) || !hasSettings(old) {
		t.Fatalf("terminal: taken over\n%s", out)
	}
	// The first setup (KEY=VALUE): a new project under a free name; the
	// orphan stays.
	out, err = plainOut(t, func() error { return setup(e.ctx, []string{"-m", dir, "network=internet"}) })
	if err != nil || spoke(out, err) {
		t.Errorf("setup: %v\n%s", err, out)
	}
	if p, _ := withSavedName(project.At(dir)); p.Name == "newapp" || !hasSettings(old) || len(goneProjects("")) != 1 {
		t.Errorf("terminal: taken over (%s)\n%s", p.Name, out)
	}
}

// move without arguments mentions --relink only when projects lost their
// directory; --relink with two arguments is a usage error.
func TestMoveNoArgsOrphans(t *testing.T) {
	_, src := moveSetup(t)
	t.Setenv("HOME", filepath.Dir(src))
	_, stderr, code := runMain(t, "move")
	if code != 2 || !strings.Contains(stderr, "want the new directory") || strings.Contains(stderr, "lost") {
		t.Errorf("no orphans: %d %q", code, stderr)
	}
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/a"), Name: "a"})
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/b"), Name: "b"})
	_, stderr, code = runMain(t, "move")
	if code != 2 || !strings.HasSuffix(stderr, "\n2 projects lost their directory: vmchamp move --relink\n") {
		t.Errorf("orphans: %d %q", code, stderr)
	}
	// Two arguments: the usage error alone.
	if _, stderr, code = runMain(t, "move", "a", "b"); code != 2 || strings.Contains(stderr, "lost") {
		t.Errorf("two arguments: %d %q", code, stderr)
	}
	if _, stderr, code = runMain(t, "move", "--relink", "a"); code != 2 || !strings.Contains(stderr, "a: the machine goes with -m: vmchamp move --relink -m a") {
		t.Errorf("--relink a: %d %q", code, stderr)
	}
}

// move --relink completes the orphans; move - offers --relink.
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
	if got := words("--relink", "-m", ""); !slices.Equal(got, []string{"app", "other"}) {
		t.Errorf("--relink -m: %q", got)
	}
	if got := words("--relink", "--machine", "o"); !slices.Equal(got, []string{"other"}) {
		t.Errorf("--relink --machine o: %q", got)
	}
	if got := words("--relink", "-m", "app", ""); len(got) > 0 {
		t.Errorf("--relink -m app: %q", got)
	}
	var b strings.Builder
	if moveComplete(context.Background(), &b, []string{"-m", "app", ""}); b.String() != "\tdirs\n" {
		t.Errorf("-m app: %q, want the new directory (by the shell)", b.String())
	}
	if got := words("--"); !slices.Equal(got, []string{"--machine", "--relink", "--yes", "--help"}) {
		t.Errorf("--: %q", got)
	}
}
