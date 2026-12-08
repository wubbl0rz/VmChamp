package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeMove is a moveEnv's machine and questions.
type fakeMove struct {
	m           *engine.Machine
	err         error
	interactive bool
	answer      bool
	asked       []string
	removed     int
	cleaned     []string
	out         bytes.Buffer
}

func (f *fakeMove) env() moveEnv {
	return moveEnv{
		out:     &f.out,
		machine: func(*project.Project) (*engine.Machine, error) { return f.m, f.err },
		remove: func(p *project.Project, m *engine.Machine) error {
			f.removed++
			return nil
		},
		lock:        func(*project.Project) (func(), error) { return func() {}, nil },
		cleanup:     func(p *project.Project) { f.cleaned = append(f.cleaned, p.Dir) },
		interactive: f.interactive,
		confirm: func(q string) (bool, error) {
			f.asked = append(f.asked, q)
			return f.answer, nil
		},
	}
}

// moveSetup makes, in its own vmchamp dirs, the project app in
// <tmp>/src/old/app with settings (no name= line: named after its
// dir), rules, a home and a build log; it returns it and <tmp>/src.
func moveSetup(t *testing.T) (*project.Project, string) {
	t.Helper()
	ui.SetColor(false)
	e := newForkEnv(t, "host")
	e.use(t)
	src := filepath.Join(e.home, "src")
	p := project.At(filepath.Join(src, "old/app"))
	mkfiles(t, p.Dir, map[string]string{"main.go": "package main\n"})
	conf, _ := p.SettingsFile()
	mkfiles(t, filepath.Dir(conf), map[string]string{filepath.Base(conf): "# vmchamp setup for " + p.Dir + "; change it with: vmchamp setup\nbackend = \"container\"\n"})
	rules, _ := p.RulesFile()
	mkfiles(t, filepath.Dir(rules), map[string]string{filepath.Base(rules): "allow name/https x.example:443\n"})
	home, _ := p.HomeDir()
	mkfiles(t, home, map[string]string{".bashrc": "x"})
	log, _ := p.BuildLogFile()
	mkfiles(t, filepath.Dir(log), map[string]string{filepath.Base(log): "built"})
	return p, src
}

// keyedThere says which of p's settings, rules, home and build log are there.
func keyedThere(p *project.Project) []string {
	var out []string
	for _, f := range []struct {
		what string
		path func() (string, error)
	}{{"settings", p.SettingsFile}, {"rules", p.RulesFile}, {"home", p.HomeDir}, {"build log", p.BuildLogFile}} {
		if path, _ := f.path(); exists(path) {
			out = append(out, f.what)
		}
	}
	return out
}

var allKeyed = []string{"settings", "rules", "home", "build log"}

// move: the directory to a new path (another name too), its files
// re-keyed, the machine's name kept, the stopped machine removed after
// asking.
func TestMoveProject(t *testing.T) {
	p, src := moveSetup(t)
	newDir := filepath.Join(src, "new/renamed")
	os.MkdirAll(filepath.Dir(newDir), 0o755)
	f := &fakeMove{m: &engine.Machine{Name: "vmchamp-app", State: "exited"}, interactive: true, answer: true}
	to, err := moveProject(context.Background(), f.env(), p, newDir, false)
	if err != nil {
		t.Fatal(err)
	}
	if to == nil || to.Dir != newDir || to.Name != "app" {
		t.Fatalf("to %+v", to)
	}
	if b, _ := os.ReadFile(filepath.Join(newDir, "main.go")); string(b) != "package main\n" || exists(p.Dir) {
		t.Error("the directory did not move")
	}
	if got := keyedThere(to); !slices.Equal(got, allKeyed) {
		t.Errorf("at the new key: %v", got)
	}
	if got := keyedThere(p); len(got) > 0 {
		t.Errorf("left at the old key: %v", got)
	}
	conf, _ := to.SettingsFile()
	if b, _ := os.ReadFile(conf); string(b) != "# vmchamp setup for "+newDir+"; change it with: vmchamp setup\nname = \"app\"\nbackend = \"container\"\n" {
		t.Errorf("settings:\n%s", b)
	}
	// What start then finds there: the same name.
	if q, _ := withSavedName(project.At(newDir)); q.Name != "app" {
		t.Errorf("start would name it %s", q.Name)
	}
	if f.removed != 1 || len(f.asked) != 1 || !strings.Contains(f.asked[0], "app's machine (exited) knows it at "+p.Dir+" and goes") {
		t.Errorf("removed %d, asked %q", f.removed, f.asked)
	}
	if !slices.Equal(f.cleaned, []string{p.Dir}) {
		t.Errorf("cleaned %v", f.cleaned)
	}
	out := f.out.String()
	if !strings.Contains(out, "moved app to "+newDir+" · directory, settings, rules, home, build log") || !strings.Contains(out, "hint: its machine is gone, vmchamp start") {
		t.Errorf("out %q", out)
	}
}

// After a plain mv: the old dir gone, the new one there; only vmchamp's
// files follow. Without a machine nothing is asked.
func TestMoveRekeyOnly(t *testing.T) {
	p, src := moveSetup(t)
	newDir := filepath.Join(src, "app")
	if err := os.Rename(p.Dir, newDir); err != nil {
		t.Fatal(err)
	}
	f := &fakeMove{}
	to, err := moveProject(context.Background(), f.env(), p, newDir, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := keyedThere(to); !slices.Equal(got, allKeyed) || len(f.asked) > 0 || f.removed > 0 {
		t.Errorf("there %v, asked %v, removed %d", got, f.asked, f.removed)
	}
	if !strings.Contains(f.out.String(), "· settings, rules") || strings.Contains(f.out.String(), "directory") {
		t.Errorf("out %q", f.out.String())
	}
}

// Each refusal changes nothing.
func TestMoveRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		prep func(t *testing.T, p *project.Project, src string, f *fakeMove) (newDir string)
		yes  bool
		want string
	}{
		{"new dir there", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			os.MkdirAll(filepath.Join(src, "taken"), 0o755)
			return filepath.Join(src, "taken")
		}, false, "is there already: move puts"},
		{"new dir a file", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			os.Rename(p.Dir, filepath.Join(src, "moved"))
			mkfiles(t, src, map[string]string{"file": "x"})
			return filepath.Join(src, "file")
		}, false, "is not a directory"},
		{"neither there", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			os.RemoveAll(p.Dir)
			return filepath.Join(src, "nowhere")
		}, false, "nothing to move"},
		{"no parent", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			return filepath.Join(src, "no/parent/app")
		}, false, "mkdir -p"},
		{"inside", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			return filepath.Join(p.Dir, "sub")
		}, false, "is inside"},
		{"same", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			return p.Dir
		}, false, "old/app already"},
		{"running", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			f.m = &engine.Machine{State: "running"}
			return filepath.Join(src, "new")
		}, true, "app is running: vmchamp stop app first"},
		{"stopped, no terminal", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			f.m = &engine.Machine{State: "exited"}
			return filepath.Join(src, "new")
		}, false, "no terminal to ask: vmchamp move --yes app"},
		{"engine down", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			f.err = errors.New("no engine")
			return filepath.Join(src, "new")
		}, true, "cannot tell whether app has a machine (no engine)"},
		{"new dir has a project", func(t *testing.T, p *project.Project, src string, f *fakeMove) string {
			q := project.At(filepath.Join(src, "new"))
			home, _ := q.HomeDir()
			os.MkdirAll(home, 0o700)
			return q.Dir
		}, false, "has a project of its own already (its home): vmchamp rm"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, src := moveSetup(t)
			f := &fakeMove{}
			newDir := c.prep(t, p, src, f)
			before := keyedThere(p)
			to, err := moveProject(context.Background(), f.env(), p, newDir, c.yes)
			if err == nil || !strings.Contains(ui.Plain(err.Error()), c.want) {
				t.Errorf("err %v, want %q", err, c.want)
			}
			if to != nil || f.removed > 0 || !slices.Equal(keyedThere(p), before) {
				t.Errorf("changed: to %v, removed %d, there %v", to, f.removed, keyedThere(p))
			}
		})
	}
	// No: nothing moved, said so.
	p, src := moveSetup(t)
	f := &fakeMove{m: &engine.Machine{State: "exited"}, interactive: true}
	if to, err := moveProject(context.Background(), f.env(), p, filepath.Join(src, "new"), false); to != nil || err != nil || f.out.String() != "nothing moved\n" {
		t.Errorf("declined: %v %v %q", to, err, f.out.String())
	}
	if !exists(p.Dir) || !slices.Equal(keyedThere(p), allKeyed) {
		t.Error("declined, but moved")
	}
	// A scratch machine has no directory.
	if _, err := moveProject(context.Background(), f.env(), project.Scratch("tmp"), src, false); err == nil {
		t.Error("moved a scratch machine")
	}
}

// moveSource finds a project by the name its settings save, also when
// its directory is gone (what start's hint names), or by its directory.
func TestMoveSource(t *testing.T) {
	p, src := moveSetup(t)
	os.Rename(p.Dir, filepath.Join(src, "app"))
	saveAs(t, &project.Project{Dir: p.Dir, Name: "named"})
	got, err := moveSource(context.Background(), "named")
	if err != nil || got.Dir != p.Dir || got.Name != "named" {
		t.Errorf("by name: %+v, %v", got, err)
	}
	got, err = moveSource(context.Background(), p.Dir)
	if err != nil || got.Dir != p.Dir || got.Name != "named" {
		t.Errorf("by dir: %+v, %v", got, err)
	}
}

// start's takeover: the one project whose directory is not there and
// had this one's name; asked in a terminal only, else a hint.
func TestTakeover(t *testing.T) {
	p, src := moveSetup(t)
	saveAs(t, &project.Project{Dir: p.Dir, Name: "app"})
	// Not candidates: another name; a dir that is there.
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/other"), Name: "other"})
	there := filepath.Join(src, "there/app")
	os.MkdirAll(there, 0o755)
	saveAs(t, &project.Project{Dir: there, Name: "there"})
	defer func(f func(string) string) { mayOnlyLookGone = f }(mayOnlyLookGone)
	mayOnlyLookGone = func(dir string) string { return "" }
	newDir := filepath.Join(src, "app")
	if err := os.Rename(p.Dir, newDir); err != nil {
		t.Fatal(err)
	}
	if got := takeoverCandidates(newDir, goneProjects(newDir)); len(got) != 1 || got[0] != (goneProject{"app", p.Dir, ""}) {
		t.Fatalf("candidates %v", got)
	}
	here := project.At(newDir)

	// No terminal: an error naming --yes, nothing moved.
	f := &fakeMove{}
	got, err := takeover(context.Background(), f.env(), here, false)
	if err == nil || got != nil || !strings.Contains(err.Error(), "start would ask: "+newDir+" has no project yet") || !strings.Contains(err.Error(), "pass --yes") || keyedThere(here) != nil {
		t.Errorf("no terminal: %v %v", got, err)
	}
	// No: nothing moved, setup asks after.
	f = &fakeMove{interactive: true}
	if got, err = takeover(context.Background(), f.env(), here, false); err != nil || got != here || len(f.asked) != 1 || keyedThere(here) != nil {
		t.Errorf("no: %v %v %v", got, err, f.asked)
	}
	if !strings.Contains(f.asked[0], newDir+" has no project yet, but app was at "+p.Dir+", which is gone. Take it over here") {
		t.Errorf("asked %q", f.asked)
	}
	// --yes, no terminal: taken over, the project started is the one
	// moved here.
	f = &fakeMove{}
	got, err = takeover(context.Background(), f.env(), here, true)
	if err != nil || got.Dir != newDir || got.Name != "app" || !slices.Equal(keyedThere(got), allKeyed) || len(f.asked) > 0 {
		t.Fatalf("yes: %+v %v, there %v, asked %v", got, err, keyedThere(got), f.asked)
	}
	// It has settings now: no question again.
	f = &fakeMove{interactive: true, answer: true}
	if _, err := takeover(context.Background(), f.env(), got, false); err != nil || len(f.asked) > 0 {
		t.Errorf("again: %v %v", err, f.asked)
	}
}

// A project whose dir may only look gone (a drive not mounted, its
// parent left empty): a candidate; the question says "not there", not
// the doubt itself (a rare case).
func TestTakeoverDoubt(t *testing.T) {
	p, src := moveSetup(t)
	saveAs(t, &project.Project{Dir: p.Dir, Name: "app"})
	defer func(f func(string) string) { mayOnlyLookGone = f }(mayOnlyLookGone)
	mayOnlyLookGone = func(string) string { return "nothing is mounted on /media/x" }
	newDir := filepath.Join(src, "app")
	os.Rename(p.Dir, newDir)
	f := &fakeMove{interactive: true}
	if _, err := takeover(context.Background(), f.env(), project.At(newDir), false); err != nil || len(f.asked) != 1 ||
		!strings.Contains(f.asked[0], ", which is not there. Take it over here") || strings.Contains(f.asked[0], "mounted") {
		t.Errorf("asked %q, %v", f.asked, err)
	}
}

// A plain mv that renamed the dir too (app → app3): no question, but
// with exactly one gone project in the same parent and of a similar
// name (renamedCandidates) a hint names vmchamp move.
func TestTakeoverRenamedHint(t *testing.T) {
	p, src := moveSetup(t)
	saveAs(t, &project.Project{Dir: p.Dir, Name: "app"})
	// Gone too, but neither in the same parent nor of a similar name:
	// not counted.
	saveAs(t, &project.Project{Dir: filepath.Join(src, "gone/other"), Name: "other"})
	defer func(f func(string) string) { mayOnlyLookGone = f }(mayOnlyLookGone)
	mayOnlyLookGone = func(string) string { return "" }
	cur := p.Dir
	mvTo := func(dir string) *project.Project {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(cur, dir); err != nil {
			t.Fatal(err)
		}
		cur = dir
		return project.At(dir)
	}
	noHint := func(what string, here *project.Project) {
		t.Helper()
		f := &fakeMove{interactive: true, answer: true}
		if got, err := takeover(context.Background(), f.env(), here, false); err != nil || got != here || f.out.Len() > 0 || len(f.asked) > 0 {
			t.Errorf("%s: %v %v, asked %v, out %q", what, got, err, f.asked, f.out.String())
		}
	}

	// Same parent, similar name: the hint.
	newDir := filepath.Join(src, "old/app3")
	here := mvTo(newDir)
	want := "hint: app was at " + p.Dir + ", which is gone: vmchamp move app " + newDir + " takes it over here\n"
	for _, interactive := range []bool{false, true} {
		f := &fakeMove{interactive: interactive, answer: true}
		got, err := takeover(context.Background(), f.env(), here, false)
		if err != nil || got != here || len(f.asked) > 0 || f.out.String() != want || keyedThere(here) != nil {
			t.Errorf("interactive %v: %v %v, asked %v, out %q", interactive, got, err, f.asked, f.out.String())
		}
	}
	// Another parent (an unrelated mkdir elsewhere): none.
	noHint("other parent", mvTo(filepath.Join(src, "new/app3")))
	// Same parent, an unrelated name: none.
	noHint("unrelated name", mvTo(filepath.Join(src, "old/shop")))
	// Two that pass (app and app2 for app3): none (which one?).
	here = mvTo(newDir)
	saveAs(t, &project.Project{Dir: filepath.Join(src, "old/app2"), Name: "app2"})
	noHint("two similar", here)
}

// Two gone projects of this name: no question, a hint for each.
func TestTakeoverSeveral(t *testing.T) {
	_, src := moveSetup(t)
	a, b := filepath.Join(src, "a/app"), filepath.Join(src, "b/app")
	saveAs(t, &project.Project{Dir: a, Name: "app"})
	saveAs(t, &project.Project{Dir: b, Name: "app-2"})
	defer func(f func(string) string) { mayOnlyLookGone = f }(mayOnlyLookGone)
	mayOnlyLookGone = func(string) string { return "" }
	dir := filepath.Join(src, "app")
	os.MkdirAll(dir, 0o755)
	f := &fakeMove{interactive: true, answer: true}
	here := project.At(dir)
	if got, err := takeover(context.Background(), f.env(), here, false); err != nil || got != here || len(f.asked) > 0 {
		t.Errorf("several: %v %v %v", got, err, f.asked)
	}
	if strings.Count(f.out.String(), "hint: app") != 2 {
		t.Errorf("out %q", f.out.String())
	}
}
