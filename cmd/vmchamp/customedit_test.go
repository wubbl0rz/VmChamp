package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/custom"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// editor is a fake editor: each call does the next step to the file
// (nil: closes it unchanged).
type editor struct {
	steps []func(text string) string
	seen  []string // what each call was given
}

func (e *editor) edit(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	e.seen = append(e.seen, string(b))
	i := len(e.seen) - 1
	if i >= len(e.steps) || e.steps[i] == nil {
		return nil
	}
	return os.WriteFile(path, []byte(e.steps[i](string(b))), 0o600)
}

func customProject(t *testing.T) (*project.Project, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("VMCHAMP_DIR", "")
	p := &project.Project{Name: "demo", Dir: t.TempDir(), User: "champ"}
	path, err := p.CustomFile()
	if err != nil {
		t.Fatal(err)
	}
	return p, path
}

const goodCustom = "run_layer() {\n\tapt-get install -y tree\n}\nrun_user() {\n\tmise install\n}\n"

func runEdit(t *testing.T, p *project.Project, e *editor) string {
	t.Helper()
	var out bytes.Buffer
	if err := editCustom(context.Background(), &out, p, e.edit); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out.String())
}

func TestEditCustomUnchanged(t *testing.T) {
	p, path := customProject(t)
	e := &editor{}
	if got := runEdit(t, p, e); got != "custom setup unchanged: nothing saved" {
		t.Fatal(got)
	}
	if e.seen[0] != custom.Template {
		t.Fatal("no template given")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a file was made")
	}
	// The editor failing (vim :cq) is closing without a change.
	var out bytes.Buffer
	if err := editCustom(context.Background(), &out, p, func(string) error { return errors.New("exit 1") }); err != nil || !strings.Contains(out.String(), "unchanged") {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestEditCustomSaved(t *testing.T) {
	p, path := customProject(t)
	e := &editor{steps: []func(string) string{func(string) string { return goodCustom }}}
	if got := runEdit(t, p, e); got != "custom setup saved: run_layer and run_user changed, the next start rebuilds the machine" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(path); string(b) != goodCustom {
		t.Fatalf("file %q", b)
	}
	// Only run_user: no rebuild.
	e = &editor{steps: []func(string) string{func(s string) string { return strings.Replace(s, "mise install", "mise install -y", 1) }}}
	if got := runEdit(t, p, e); got != "custom setup saved: run_user changed, it runs at the next start" {
		t.Fatal(got)
	}
	// A comment outside: nothing changes what runs.
	e = &editor{steps: []func(string) string{func(s string) string { return "# mine\n" + s }}}
	if got := runEdit(t, p, e); got != "custom setup saved: no change to what runs" {
		t.Fatal(got)
	}
}

// A broken one: the editor again with the error on top; fixed: saved
// without the note; closed unchanged: the previous file stays.
func TestEditCustomBroken(t *testing.T) {
	p, path := customProject(t)
	writeCustom(path, goodCustom)
	e := &editor{steps: []func(string) string{
		func(s string) string { return "echo outside\n" + s },
		func(s string) string { return strings.Replace(s, "echo outside\n", "", 1) },
	}}
	if got := runEdit(t, p, e); got != "custom setup saved: no change to what runs" {
		t.Fatal(got)
	}
	if len(e.seen) != 2 || !strings.HasPrefix(e.seen[1], editNote+"not saved") || !strings.Contains(e.seen[1], "line 1: only comments") {
		t.Fatalf("second time given %q", e.seen)
	}
	if b, _ := os.ReadFile(path); string(b) != goodCustom {
		t.Fatalf("file %q", b)
	}

	e = &editor{steps: []func(string) string{func(s string) string { return strings.Replace(s, "run_user() {", "run_usr() {", 1) }}}
	if got := runEdit(t, p, e); got != "custom setup not saved: the previous one stays" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(path); string(b) != goodCustom {
		t.Fatalf("file changed: %q", b)
	}
	// sh -n's errors too.
	e = &editor{steps: []func(string) string{func(s string) string { return strings.Replace(s, "mise install", "if true; then", 1) }}}
	runEdit(t, p, e)
	if len(e.seen) != 2 || !strings.Contains(e.seen[1], editNote+"  run_user: ") {
		t.Fatalf("given %q", e.seen)
	}
}

// Emptied: the template in the editor again, saying so on top and in
// the terminal; closed so, it is saved without the note.
func TestEditCustomEmptied(t *testing.T) {
	p, path := customProject(t)
	writeCustom(path, goodCustom)
	e := &editor{steps: []func(string) string{func(string) string { return "\n" }}}
	got := runEdit(t, p, e)
	if got != "custom setup emptied: the default is back in the editor\ncustom setup saved: run_layer changed, the next start rebuilds the machine; run_user is empty, it no longer runs" {
		t.Fatal(got)
	}
	if len(e.seen) != 2 || e.seen[1] != resetLines+custom.Template {
		t.Fatalf("given %q", e.seen)
	}
	if b, _ := os.ReadFile(path); string(b) != custom.Template {
		t.Fatalf("file %q", b)
	}
}

// The template saved where there was none: nothing runs.
func TestEditCustomTemplate(t *testing.T) {
	p, path := customProject(t)
	e := &editor{steps: []func(string) string{func(string) string { return "" }}}
	if got := runEdit(t, p, e); got != "custom setup emptied: the default is back in the editor\ncustom setup saved: the empty template (nothing runs)" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(path); string(b) != custom.Template {
		t.Fatalf("file %q", b)
	}
}

// Emptied twice, then a line added below the note: the note goes,
// what the user wrote stays.
func TestEditCustomEmptiedTwice(t *testing.T) {
	p, path := customProject(t)
	writeCustom(path, goodCustom)
	e := &editor{steps: []func(string) string{
		func(string) string { return "" },
		func(s string) string { return strings.Replace(s, custom.Template, "", 1) },
		func(s string) string { return s + "# mine\n" },
	}}
	got := runEdit(t, p, e)
	if strings.Count(got, "custom setup emptied") != 2 {
		t.Fatal(got)
	}
	if len(e.seen) != 3 || e.seen[2] != resetLines+custom.Template {
		t.Fatalf("given %q", e.seen)
	}
	if b, _ := os.ReadFile(path); string(b) != custom.Template+"# mine\n" {
		t.Fatalf("file %q", b)
	}
}

func TestCustomState(t *testing.T) {
	p, path := customProject(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if got := customState(p); got != "empty" {
		t.Fatal(got)
	}
	writeCustom(path, goodCustom)
	if got := customState(p); got != "run_layer · run_user not run yet" {
		t.Fatal(got)
	}
	sc, _ := custom.Parse(goodCustom)
	recordCustomState(p, custom.Hash(sc.UserBody), "failed")
	if got := customState(p); got != "run_layer · run_user failed" {
		t.Fatal(got)
	}
	writeCustom(path, "nope\n")
	if got := customState(p); !strings.HasPrefix(got, "broken") {
		t.Fatal(got)
	}
}
