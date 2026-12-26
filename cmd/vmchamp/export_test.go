package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// typeAnswer makes the next questions read text, in a terminal.
func typeAnswer(t *testing.T, text string) {
	t.Helper()
	fakeTerminal(t, true)
	old := stdin
	stdin = bufio.NewReader(strings.NewReader(text))
	t.Cleanup(func() { stdin = old })
}

// exported is a project's export file, made by the command, and a target
// environment in use.
func exported(t *testing.T, settings string, args ...string) (file string, te forkEnv) {
	t.Helper()
	e := fakeProject(t)
	old := ui.SetColor(false)
	t.Cleanup(func() { ui.SetColor(old) })
	if err := e.vm.Down(e.ctx, io.Discard, e.p.VM()); err != nil {
		t.Fatal(err)
	}
	se := newForkEnv(t, "source")
	se.use(t)
	t.Setenv("HOME", se.home)
	p := sourceProject(t, se)
	conf, _ := p.SettingsFile()
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	// Without its engine: a saved one is registered for the whole process.
	text := strings.Replace(string(b), "engine = \"docker\"\nengine_host = \"unix:///run/docker.sock\"\n", "", 1)
	if setsKey(text, "engine") {
		t.Fatalf("settings name an engine:\n%s", text)
	}
	b = []byte(text + settings)
	if err := os.WriteFile(conf, b, 0o600); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(t.TempDir(), "x.vmchamp")
	out, err := plainOut(t, func() error { return exportCmd(t.Context(), append([]string{"-m", p.Dir, "-o", file}, args...)) })
	if err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	wantSaid(t, "export", out, "exported app to "+file, "warning: the file is not encrypted, with the ssh keys, tokens and shell history of the home: only you can read it here",
		"vmchamp import x.vmchamp")
	te = newForkEnv(t, "target")
	te.use(t)
	t.Setenv("HOME", te.home)
	t.Chdir(filepath.Join(te.home, "src"))
	return file, te
}

func TestExportImport(t *testing.T) {
	file, te := exported(t, "auth = [\"claude\", \"ssh\"]\nssh_keys = [\"gh\"]\nmounts = [\"/srv\"]\n")
	run := func(args ...string) (string, error) {
		return plainOut(t, func() error { return importCmd(t.Context(), args) })
	}
	dir := filepath.Join(te.home, "src/app")
	p := project.At(dir)
	conf, _ := p.SettingsFile()

	// No terminal: an error that names --yes; no: nothing changes.
	if _, err := run(file); err == nil || !strings.Contains(err.Error(), "no terminal to ask: vmchamp import --yes "+file) {
		t.Errorf("no terminal: %v", err)
	}
	typeAnswer(t, "n\n")
	out, err := run(file)
	if err != nil || !strings.Contains(out, "nothing imported") {
		t.Errorf("no: %v\n%s", err, out)
	}
	wantSaid(t, "the question", out, "app from "+file+" · made on ", "project     ~/src/app · ", "settings    container · debian · network filtered",
		"logins      claude, ssh · left out", "groups      @office · global, added here", "features    mine · added to yours, installed as root in the machine",
		"network rules\n    allow name/https @office:@https\n")
	if exists(dir) || exists(conf) {
		t.Fatal("no, and yet something is there")
	}

	out, err = run("--yes", file)
	if err != nil {
		t.Fatalf("--yes: %v\n%s", err, out)
	}
	wantSaid(t, "import", out, "imported app to ~/src/app · ", "vmchamp start -m "+dir+" builds the machine", "the logins (claude, ssh) are not set up here")
	b, _ := os.ReadFile(conf)
	for _, k := range []string{"auth", "ssh_keys", "mounts", "engine"} {
		if setsKey(string(b), k) {
			t.Errorf("settings have %s of the file:\n%s", k, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "main.go")); string(b) != "package main\n" {
		t.Error("the directory")
	}
	home, _ := p.HomeDir()
	if b, _ := os.ReadFile(filepath.Join(home, ".ssh/id_ed25519")); string(b) != "secret" {
		t.Error("the home")
	}

	// Again, elsewhere: the name is taken.
	if _, err := run("--yes", file, filepath.Join(te.home, "src/two")); err == nil || !strings.Contains(err.Error(), "another project named app") {
		t.Errorf("again: %v", err)
	}
}

// A file without the directory needs DIR, which must be there; DIR is
// checked as start checks it.
func TestImportDir(t *testing.T) {
	file, te := exported(t, "", "--no-dir")
	run := func(args ...string) error {
		_, err := plainOut(t, func() error { return importCmd(t.Context(), append([]string{"--yes"}, args...)) })
		return err
	}
	if err := run(file); err == nil || !strings.Contains(err.Error(), "vmchamp import "+file+" DIR") {
		t.Errorf("without DIR: %v", err)
	}
	mine := filepath.Join(te.home, "src/mine")
	if err := run(file, mine); err == nil || !strings.Contains(err.Error(), "must be there already") {
		t.Errorf("DIR not there: %v", err)
	}
	ssh := filepath.Join(te.home, ".ssh/x")
	os.MkdirAll(ssh, 0o700)
	if err := run(file, ssh); err == nil || !strings.Contains(err.Error(), "a directory of vmchamp or ssh") {
		t.Errorf("in ~/.ssh: %v", err)
	}
	mkfiles(t, mine, map[string]string{"kept": "x"})
	if err := run(file, mine); err != nil {
		t.Error(err)
	}
	if ents, _ := os.ReadDir(mine); len(ents) != 1 {
		t.Errorf("wrote into the directory: %v", ents)
	}
}

// planOf is Check's plan of src for pl.
func planOf(src *forkSrc, pl *fork.Place) (*fork.Plan, error) {
	return fork.Check(src.m, pl, func(string) int64 { return 0 })
}

// What opens the host is said before the question: network all, a group in
// the place of one of vmchamp, git hooks after.
func TestImportWarns(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	isolatedProject(t)
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	se.use(t)
	p := sourceProject(t, se)
	conf, _ := p.SettingsFile()
	os.WriteFile(conf, []byte("name = \"app\"\nbackend = \"vm\"\nnetwork = \"all\"\ngpu = \"native\"\n"), 0o600)
	rules, _ := p.RulesFile()
	os.WriteFile(rules, []byte("# mine\nallow name/https @github:@https \x1b[31m# x\nallow ip/tcp @host:5432\n"), 0o600)
	gf, _ := project.GroupsFile()
	os.WriteFile(gf, []byte("group @github\n  include evil.example\n"), 0o600)
	src, err := forkSource(p, "app", false)
	if err != nil {
		t.Skip("settings of a vm do not read here: ", err)
	}
	te.use(t)
	t.Setenv("HOME", te.home)
	im := &importSrc{file: "/x/app.vmchamp", dir: filepath.Join(te.home, "src/app"), machines: func() ([]engine.Machine, error) { return nil, nil },
		confirm: func() error { return errNotImported }}
	pl, err := im.place(src.m)
	if err != nil {
		t.Fatal(err)
	}
	src.m.From = "x\x1b]0;evil\x07\ny"
	plan, err := planOf(src, pl)
	if err != nil {
		t.Fatal(err)
	}
	im.plan = plan
	var b strings.Builder
	im.show(&b)
	wantSaid(t, "the question", b.String(), "gpu         native · the machine uses the GPU of this host", "    allow ip/tcp @host:5432\n",
		"warning: network all: the machine reaches this host and its networks", "warning: the group @github takes the place of the one of vmchamp")
	if strings.ContainsAny(b.String(), "\x1b\x07") {
		t.Errorf("escapes of the file: %q", b.String())
	}
}

func TestExportPath(t *testing.T) {
	se := newForkEnv(t, "source")
	se.use(t)
	t.Setenv("HOME", se.home)
	p := sourceProject(t, se)
	now := time.Date(2027, 1, 31, 12, 0, 0, 0, time.Local)
	name := "app-2027-01-31.vmchamp"
	home, _ := p.HomeDir()
	sub := filepath.Join(p.Dir, "sub")
	os.Mkdir(sub, 0o755)
	link := filepath.Join(se.home, "link")
	os.Symlink(p.Dir, link)
	other := t.TempDir()
	mkfiles(t, other, map[string]string{"there": ""})
	for _, c := range []struct{ cwd, out, want, err string }{
		{other, "", filepath.Join(other, name), ""},
		{p.Dir, "", filepath.Join(filepath.Dir(p.Dir), name), ""},
		{sub, "", filepath.Join(filepath.Dir(p.Dir), name), ""},
		{p.Dir, other, filepath.Join(other, name), ""},
		{other, "x", filepath.Join(other, "x"), ""},
		{p.Dir, "x", "", "where the machine reads and writes"},
		{other, link + "/x", "", "where the machine reads and writes"},
		{other, home + "/x", "", "where the machine reads and writes"},
		{other, "there", "", "is there already"},
		{other, "gone/x", "", "no directory"},
		{other, "gone/", "", "no directory"},
	} {
		t.Chdir(c.cwd)
		got, err := exportPath(p, c.out, now)
		if got != c.want || (c.err == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("in %s, -o %q: %q, %v; want %q, %q", c.cwd, c.out, got, err, c.want, c.err)
		}
	}
}

// A running machine and the login machine are refused.
func TestExportRefused(t *testing.T) {
	e := fakeProject(t)
	file := filepath.Join(t.TempDir(), "x")
	_, err := plainOut(t, func() error { return exportCmd(e.ctx, []string{"-m", e.p.Dir, "-o", file}) })
	if err == nil || !strings.Contains(err.Error(), "vmchamp stop -m") || exists(file) {
		t.Errorf("running: %v", err)
	}
	if err := exportCmd(e.ctx, []string{"-m", project.LoginName}); !errors.Is(err, errLoginManaged) {
		t.Errorf("login machine: %v", err)
	}
}

func TestExportImportComplete(t *testing.T) {
	isolatedProject(t)
	words := func(f func(context.Context, io.Writer, []string), ws ...string) []string {
		var b strings.Builder
		f(t.Context(), &b, ws)
		return strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	}
	if got := words(exportComplete, "-"); !slices.Contains(got, "--output\twrite to FILE, or into that directory") || !slices.Contains(got, "--no-dir\tleave the project directory out") {
		t.Errorf("export -: %q", got)
	}
	for _, c := range []struct {
		got  []string
		want string
	}{
		{words(exportComplete, "-o", ""), "\tkeyfiles"},
		{words(exportComplete, ""), ""},
		{words(importComplete, ""), "\tkeyfiles"},
		{words(importComplete, "--yes", "a.vmchamp", ""), "\tdirs"},
		{words(importComplete, "a", "b", ""), ""},
	} {
		if len(c.got) != 1 || c.got[0] != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}
