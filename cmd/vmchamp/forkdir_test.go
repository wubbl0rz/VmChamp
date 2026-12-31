package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// localFork is a setup with the project app in ~/src/app, more its settings'
// last lines, the current directory ~/src, no machine and no engine.
func localFork(t *testing.T, more string) (forkEnv, *project.Project) {
	t.Helper()
	e := fakeProject(t)
	old := ui.SetColor(false)
	t.Cleanup(func() { ui.SetColor(old) })
	if err := e.vm.Down(e.ctx, io.Discard, e.p.VM()); err != nil {
		t.Fatal(err)
	}
	se := newForkEnv(t, "one")
	se.use(t)
	t.Setenv("HOME", se.home)
	p := sourceProject(t, se)
	conf, _ := p.SettingsFile()
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), "engine = \"docker\"\nengine_host = \"unix:///run/docker.sock\"\n", "", 1)
	if err := os.WriteFile(conf, []byte(text+more), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(se.home, "src"))
	return se, p
}

// oneSpace is s with one space for each run of them.
func oneSpace(s string) string { return regexp.MustCompile(` +`).ReplaceAllString(s, " ") }

func runFork(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return plainOut(t, func() error { return forkCmd(t.Context(), args) })
}

// entriesOf is every entry below dir: its mode, time and content.
func entriesOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			m[path] = fi.Mode().String() // a new neighbour changes its time
		case fi.Mode()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(path)
			m[path] = "-> " + to
		default:
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			m[path] = fi.Mode().String() + fi.ModTime().String() + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// unchanged checks that all of before is as it was; what is new is returned.
func unchanged(t *testing.T, before map[string]string, dir string) []string {
	t.Helper()
	after := entriesOf(t, dir)
	for path, was := range before {
		if now, ok := after[path]; !ok {
			t.Errorf("%s is gone", path)
		} else if now != was {
			t.Errorf("%s changed:\n%q\nwas\n%q", path, now, was)
		}
	}
	var added []string
	for path := range after {
		if _, ok := before[path]; !ok {
			added = append(added, path)
		}
	}
	return added
}

// A renamed copy beside its source in one setup: all that carries the old
// name or directory is the copy's own, and nothing of the source changes.
func TestForkDirSideBySide(t *testing.T) {
	data := t.TempDir()
	e, p := localFork(t, "auth = [\"claude\", \"ssh\"]\nssh_keys = [\"gh:confirm\"]\nmounts = [\""+data+":rw\", \"/srv\"]\ndevices = [\"1050:0407\"]\n")
	custom, _ := p.CustomFile()
	home, _ := p.HomeDir()
	mkfiles(t, filepath.Dir(custom), map[string]string{filepath.Base(custom): "run_layer() { :; }\n"})
	mkfiles(t, home, map[string]string{".claude/.credentials.json": "login"})
	before := entriesOf(t, e.root)

	out, err := runFork(t, "--yes", "-m", p.Dir, "--name", "fedora", "app two")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	unchanged(t, before, e.root)
	dir := filepath.Join(e.home, "src/app two")
	wantSaid(t, "fork", oneSpace(out), "app to ~/src/app two\n", "name fedora", "goes along", "mounts "+data+":rw, /srv · go along: both machines write in the rw ones",
		"ssh keys gh:confirm · go along", "usb devices 1050:0407 · left out: set them up in the copy again", "forked app to ~/src/app two as fedora · ",
		"vmchamp start -m '"+dir+"' builds the machine", "usb devices left out: set them up in the copy again")
	for _, no := range []string{"groups", "features", "the target", "there again", "logins"} {
		if strings.Contains(out, no) {
			t.Errorf("says %q:\n%s", no, out)
		}
	}

	c := project.At(dir)
	conf, _ := c.SettingsFile()
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	s, err := settings.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "fedora" || s.Mounts != data+":rw,/srv" || s.Devices != "" || !slices.Equal(s.SSHKeys, []string{"gh:confirm"}) || !s.AuthSSH() || !s.AuthClaude() || !strings.HasPrefix(string(b), "# vmchamp setup for "+dir+";") {
		t.Errorf("the copy's settings:\n%s", b)
	}
	for _, f := range []struct {
		get  func() (string, error)
		want string
	}{{c.RulesFile, "allow name/https @office:@https\n"}, {c.CustomFile, "run_layer() { :; }\n"}} {
		path, _ := f.get()
		if b, _ := os.ReadFile(path); string(b) != f.want {
			t.Errorf("%s: %q", path, b)
		}
	}
	chome, _ := c.HomeDir()
	if b, _ := os.ReadFile(filepath.Join(chome, ".ssh/id_ed25519")); string(b) != "secret" || chome == home {
		t.Errorf("the copy's home %s: %q", chome, b)
	}
	if exists(filepath.Join(chome, ".claude/.credentials.json")) {
		t.Error("the login went along")
	}
	mf, _ := c.MountsFile()
	if rec, err := mounts.LoadReals(mf); err != nil || rec["/srv"] == "" || len(rec) != 2 {
		t.Errorf("the copy's mounts record: %v %v", rec, err)
	}
	// The vmchamp agent lets the copy use the key by its settings alone.
	if used, err := sshKeyUsers("gh"); err != nil || len(used) != 2 {
		t.Errorf("machines with the key gh: %v %v", used, err)
	}
	// Both are found by their names.
	if a, b := savedProject("app"), savedProject("fedora"); a == nil || a.Dir != p.Dir || b == nil || b.Dir != dir || a.VM() == b.VM() {
		t.Errorf("app %+v, fedora %+v", a, b)
	}

	// What the copy does stays in it.
	mkfiles(t, dir, map[string]string{"main.go": "changed"})
	mkfiles(t, chome, map[string]string{".bashrc": "changed"})
	unchanged(t, before, e.root)

	// The names are taken now, in every form.
	file := filepath.Join(t.TempDir(), "x.vmchamp")
	if out, err := runFork(t, "-m", p.Dir, "--save", file); err != nil {
		t.Fatalf("--save: %v\n%s", err, out)
	}
	before = entriesOf(t, e.root)
	for _, args := range [][]string{
		{"--yes", "-m", p.Dir, "--name", "fedora", "three"},
		{"--yes", "-m", p.Dir, "fedora"}, // named like the directory
		{"--yes", "--name", "fedora", "--from", file, "three"},
		{"--yes", "--from", file, "three"},
	} {
		_, err := runFork(t, args...)
		if err == nil || !strings.Contains(err.Error(), "this host has another project named ") || !strings.HasSuffix(err.Error(), "): --name NEW gives the copy another name") {
			t.Errorf("%v: %v", args, err)
		}
	}
	src, err := forkSource(p, "~/src/three", false)
	if err != nil {
		t.Fatal(err)
	}
	src.rename("fedora")
	if _, _, err := forkRun(t, src, e, nil); err == nil || err.Error() != "me@target has another project named fedora ("+dir+"): --name NEW gives the copy another name" {
		t.Errorf("over ssh: %v", err)
	}
	if added := unchanged(t, before, e.root); len(added) > 0 {
		t.Errorf("a refused fork made %v", added)
	}
	// And a free one from the file.
	if out, err := runFork(t, "--yes", "--name", "four", "--from", file); err != nil || !strings.Contains(oneSpace(out), "name four · app in the file") || !strings.Contains(out, "forked four to ~/src/four") {
		t.Errorf("--from --name: %v\n%s", err, out)
	}
	if q := savedProject("four"); q == nil || q.Dir != filepath.Join(e.home, "src/four") {
		t.Errorf("four: %+v", q)
	}
}

// --name over ssh: another setup's copy has the new name.
func TestForkNameOtherSetup(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	se.use(t)
	p := sourceProject(t, se)
	src, err := forkSource(p, "~/src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	src.rename("new")
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	var shown bytes.Buffer
	src.show(&shown, "target:src/app")
	wantSaid(t, "the question", shown.String(), "app to target:src/app\n", "    name        new\n")
	if _, _, err := forkRun(t, src, te, nil); err != nil {
		t.Fatal(err)
	}
	if q := savedProject("new"); q == nil || q.Dir != filepath.Join(te.home, "src/app") || savedProject("app") != nil {
		t.Errorf("new there: %+v", q)
	}
}

// Without a yes, and where no copy may go, nothing changes.
func TestForkDirRefused(t *testing.T) {
	e, p := localFork(t, "")
	home, _ := p.HomeDir()
	mkfiles(t, e.home, map[string]string{"src/there/x": "", ".ssh/config": ""})
	os.Symlink(p.Dir, filepath.Join(e.home, "src/link"))
	before := entriesOf(t, e.root)
	for _, c := range []struct {
		want string
		args []string
	}{
		{"is there already", []string{"there"}},
		{"is the project directory of app itself", []string{"app"}},
		{"is the project directory of app itself", []string{"--no-dir", p.Dir}},
		{"lies in ~/src/app (the project directory of app)", []string{"app/sub"}},
		{"lies in ~/src/app (the project directory of app)", []string{"--no-dir", "link"}},
		{"lies in ~/src/app (the project directory of app)", []string{"link/sub"}},
		{"holds ~/src/app (the project directory of app)", []string{"--no-dir", "."}},
		{"(the home of app)", []string{home + "/copy"}},
		{"a directory of vmchamp or ssh", []string{e.home + "/.ssh/copy"}},
		{"with --no-dir it must be there already", []string{"--no-dir", "gone"}},
		{"has no " + e.home + "/src/gone to put copy in: mkdir -p", []string{"gone/copy"}},
		{"has a \":\" in its path", []string{"./a:b"}},
		{"is the login machine of vmchamp auth: name the copy with --name NEW", []string{"vmchamp-auth"}},
		{"no terminal to ask: vmchamp fork -m " + p.Dir + " copy --yes", nil},
	} {
		args := append([]string{"--yes", "-m", p.Dir}, c.args...)
		if c.args == nil {
			args = []string{"-m", p.Dir, "copy"}
		}
		out, err := runFork(t, args...)
		if err == nil || !strings.Contains(err.Error(), c.want) && !(c.want == "is there already" && strings.Contains(err.Error(), "already, and fork never writes into it")) {
			t.Errorf("%v: %v, want %q\n%s", args, err, c.want, out)
		}
	}
	typeAnswer(t, "n\n")
	if out, err := runFork(t, "-m", p.Dir, "copy"); err != nil || !strings.HasSuffix(strings.TrimSpace(out), "nothing forked") {
		t.Errorf("no: %v\n%s", err, out)
	}
	if added := unchanged(t, before, e.root); len(added) > 0 {
		t.Errorf("made %v", added)
	}
	for _, args := range [][]string{{"--name", "A b", "copy"}, {"--name", "vmchamp-auth", "copy"}, {"--name=", "h:copy"}} {
		if _, stderr, code := runMain(t, append([]string{"fork"}, args...)...); code != 2 || !strings.Contains(stderr, "--name: ") {
			t.Errorf("%v: exit %d %s", args, code, stderr)
		}
	}
}

// --no-dir: into a directory that is there, which stays as it is.
func TestForkDirNoDir(t *testing.T) {
	e, p := localFork(t, "")
	mkfiles(t, e.home, map[string]string{"src/tree/kept": "x"})
	before := entriesOf(t, filepath.Join(e.home, "src"))
	if out, err := runFork(t, "--yes", "-m", p.Dir, "--no-dir", "tree"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if added := unchanged(t, before, filepath.Join(e.home, "src")); len(added) > 0 {
		t.Errorf("made %v", added)
	}
	if q := savedProject("tree"); q == nil {
		t.Error("no project tree")
	}
	if _, err := runFork(t, "--yes", "-m", p.Dir, "--no-dir", "tree"); err == nil || !strings.Contains(err.Error(), "this host has a project in "+filepath.Join(e.home, "src/tree")+" already (its home, rules, settings)") {
		t.Errorf("again: %v", err)
	}
}

// A scratch machine is copied under a new name, without a directory.
func TestForkScratchHere(t *testing.T) {
	e, _ := localFork(t, "")
	sp := project.Scratch("try")
	conf, _ := sp.SettingsFile()
	data := t.TempDir()
	mkfiles(t, filepath.Dir(conf), map[string]string{filepath.Base(conf): "# vmchamp setup for the scratch machine try; change it with: vmchamp setup\nname = \"try\"\ndistro = \"debian\"\nbackend = \"container\"\nmounts = [\"" + data + "\"]\nauth = [\"ssh\"]\nssh_keys = [\"gh\"]\n"})
	home, _ := sp.HomeDir()
	mkfiles(t, home, map[string]string{"notes": "x"})
	before := entriesOf(t, e.root)
	out, err := runFork(t, "--yes", "-m", "try", "--name", "try2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantSaid(t, "fork", out, "forked try as try2 · ", "vmchamp scratch -m try2 builds the machine")
	unchanged(t, before, e.root)
	if s, err := settingsOf(project.Scratch("try2")); err != nil || s == nil || s.Mounts != data || !slices.Equal(s.SSHKeys, []string{"gh"}) {
		t.Errorf("settings of try2: %+v %v", s, err)
	}
	chome, _ := project.Scratch("try2").HomeDir()
	if b, _ := os.ReadFile(filepath.Join(chome, "notes")); string(b) != "x" {
		t.Error("the home")
	}
	if _, err := runFork(t, "--yes", "-m", "try", "--name", "try2"); err == nil || !strings.Contains(err.Error(), "the scratch machine try2 already") || !strings.Contains(err.Error(), "--name NEW") {
		t.Errorf("again: %v", err)
	}
}

// A cloned project's remote vmchamp names the machine: the copy's its own.
func TestForkDirCloneRemote(t *testing.T) {
	e, p := localFork(t, "clone = true\n")
	os.RemoveAll(filepath.Join(p.Dir, ".git"))
	gitRepo(t, p.Dir)
	url := func(dir string) string {
		out, err := exec.Command("git", "-C", dir, "remote", "get-url", "vmchamp").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if err := ensureRemote(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	was := url(p.Dir)
	if out, err := runFork(t, "--yes", "-m", p.Dir, "two"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	two := project.At(filepath.Join(e.home, "src/two"))
	if got := url(two.Dir); got != machineURL(two) || got == was || url(p.Dir) != was {
		t.Errorf("the copy's remote %s, the project's %s (was %s)", got, url(p.Dir), was)
	}
}

// A copy of a git worktree shares its index: fork warns.
func TestForkDirWorktree(t *testing.T) {
	_, p := localFork(t, "")
	os.RemoveAll(filepath.Join(p.Dir, ".git"))
	mkfiles(t, p.Dir, map[string]string{".git": "gitdir: /nowhere/.git/worktrees/app\n"})
	typeAnswer(t, "n\n")
	out, err := runFork(t, "-m", p.Dir, "two")
	if err != nil {
		t.Fatal(err)
	}
	wantSaid(t, "the question", out, "warning: the project is a git worktree", "git worktree add ", "then fork with --no-dir")
}

// The copy stays on the engine of the project; another host's does not.
func TestForkDirEngine(t *testing.T) {
	e, p := localFork(t, "")
	dir := filepath.Join(e.home, "src/two")
	src, err := forkSource(p, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	src.local = true
	src.rename("two")
	src.s.Engine, src.s.EngineHost = engine.KindPodman, "unix:///run/x.sock"
	if out, err := plainOut(t, func() error { return forkLocal(t.Context(), src, func() error { return nil }) }); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	conf, _ := project.At(dir).SettingsFile()
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "engine_host = \"unix:///run/x.sock\"") {
		t.Errorf("settings:\n%s", b)
	}
}

// Ctrl+C while the parts go leaves nothing.
func TestForkDirCancelled(t *testing.T) {
	e, p := localFork(t, "")
	src, err := forkSource(p, filepath.Join(e.home, "src/two"), false)
	if err != nil {
		t.Fatal(err)
	}
	src.local = true
	src.rename("two")
	before := entriesOf(t, e.root)
	ctx, cancel := context.WithCancel(t.Context())
	_, err = plainOut(t, func() error {
		return forkLocal(ctx, src, func() error { cancel(); return nil })
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	for _, path := range unchanged(t, before, e.root) {
		if fi, err := os.Lstat(path); err != nil || !fi.IsDir() || strings.Contains(path, "two") {
			t.Errorf("left %s", path)
		}
	}
	journals, _ := project.ForkDir()
	if left := fork.Stale(journals); len(left) > 0 {
		t.Errorf("journals left: %v", left)
	}
}

func TestForkComplete(t *testing.T) {
	isolatedProject(t)
	for _, c := range []struct{ line, want string }{
		{"", "\tdirs\n"},
		{"--yes ~/s", "\tdirs\n"},
		{"--name ", ""},
		{"--name new ", "\tdirs\n"},
		{"--name=new ", "\tdirs\n"},
		{"host:sr", ""},
		{"dir ", ""},
		{"--from ", "\tkeyfiles\n"},
		{"--from f ", "\tdirs\n"},
		{"--save f ", ""},
		{"-m ./", "\tdirs\n"},
		{"-m app --na", "--name\tname the copy NEW\n"},
		{"--name a --na", ""},
	} {
		var b strings.Builder
		forkComplete(t.Context(), &b, strings.Split(c.line, " "))
		if b.String() != c.want {
			t.Errorf("fork %s: %q, want %q", c.line, b.String(), c.want)
		}
	}
}

// Mounts a start of the copy would refuse are left out, with why; one whose
// link changed since it was added does not become right in the copy.
func TestForkDirMountsLeft(t *testing.T) {
	d := t.TempDir()
	mkfiles(t, d, map[string]string{"ok/x": "", "in/tree/x": "", "a/x": "", "b/x": "", "file": ""})
	link := filepath.Join(d, "link")
	os.Symlink(filepath.Join(d, "a"), link)
	list := func(names ...string) string {
		var q []string
		for _, n := range names {
			q = append(q, "\""+filepath.Join(d, n)+"\"")
		}
		return strings.Join(q, ", ")
	}
	e, p := localFork(t, "")
	conf, _ := p.SettingsFile()
	b, _ := os.ReadFile(conf)
	sub := filepath.Join(p.Dir, "sub")
	os.Mkdir(sub, 0o755)
	tree := filepath.Join(d, "in/tree")
	os.WriteFile(conf, []byte(string(b)+"mounts = ["+list("ok", "in/tree", "gone", "file", "link")+", \""+sub+"\"]\n"), 0o600)
	rec, _ := p.MountsFile()
	if err := mounts.SaveReals(rec, mounts.Reals{link: filepath.Join(d, "a")}); err != nil {
		t.Fatal(err)
	}
	os.Remove(link)
	os.Symlink(filepath.Join(d, "b"), link)
	before := entriesOf(t, e.root)
	out, err := runFork(t, "--yes", "-m", p.Dir, "--name", "tree", "--no-dir", tree)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	unchanged(t, before, e.root)
	ok := filepath.Join(d, "ok")
	wantSaid(t, "fork", oneSpace(out), "mounts "+ok+" · go along\n",
		"warning: the mount "+tree+" is left out: it is the project directory or in it",
		"warning: the mount "+filepath.Join(d, "gone")+" is left out: there is no such directory",
		"warning: the mount "+filepath.Join(d, "file")+" is left out: only directories can be mounted",
		"warning: the mount "+link+" is left out: it leads to "+filepath.Join(d, "b")+" now, but led to "+filepath.Join(d, "a"),
		"warning: the mount "+sub+" is left out: it is the project directory or in it")
	c := project.At(tree)
	c.Name = "tree"
	s, err := settingsOf(c)
	if err != nil || s == nil || s.Mounts != ok {
		t.Fatalf("the copy's settings: %+v %v", s, err)
	}
	if ms, err := resolveMounts(c, s); err != nil || len(ms) != 1 {
		t.Errorf("start of the copy: %v %v", ms, err)
	}
}

// A copy with a name of its own is found by it before its first start: by
// target, so by every command's -m, and by Tab; a machine of that name wins,
// a directory of that name does not.
func TestForkNamedTarget(t *testing.T) {
	e, _ := localFork(t, "")
	ctx := t.Context()
	if out, err := runFork(t, "--yes", "-m", "app", "--name", "two", "copy"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	dir := filepath.Join(e.home, "src/copy")
	is := func(what, arg, want string) {
		t.Helper()
		if p, err := target(ctx, arg); err != nil || p.Dir != want || want == dir && p.Name != "two" {
			t.Errorf("%s: target(%q) = %+v, %v; want %s", what, arg, p, err, want)
		}
	}
	is("by name", "two", dir)
	is("by directory", "./copy", dir)
	// Its exit code is the engine's here: there is none.
	if out, stderr, _ := runMain(t, "status", "-m", "two"); !strings.HasPrefix(out, "two  ") {
		t.Errorf("status -m two:\n%s%s", out, stderr)
	}
	words := func(scratch bool, cur string) string {
		var b strings.Builder
		machinesComplete(ctx, &b, []string{"-m", cur}, scratch)
		return b.String()
	}
	if got := words(false, "tw"); got != "two\tno machine yet · ~/src/copy\n" && got != "two\tsettings saved · ~/src/copy\n" {
		t.Errorf("Tab after -m tw: %q", got)
	}
	if got := words(true, "tw"); got != "" {
		t.Errorf("Tab after scratch -m tw: %q", got)
	}
	// A directory of that name in the current one.
	other := filepath.Join(e.home, "src/two")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	is("a directory too", "two", dir)
	is("the directory", "./two", other)
	// The directory's own project saved under the same name.
	saveAs(t, &project.Project{Dir: other, Name: "two"})
	is("two projects of one name", "two", other)
	// Its directory is gone: Tab does not offer it, rm still finds it.
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := words(false, "tw"); strings.Contains(got, "two") {
		t.Errorf("Tab offers a project without its directory: %q", got)
	}
	if p, err := target(ctx, "two"); err != nil || p.Name != "two" {
		t.Errorf("without its directory: %+v, %v", p, err)
	}
}

// The machine of a name wins over the saved settings of another project.
func TestTargetMachineWins(t *testing.T) {
	e := fakeProject(t)
	saveAs(t, &project.Project{Dir: "/x/other", Name: e.p.Name})
	if p, err := target(e.ctx, e.p.Name); err != nil || p.Dir != e.p.Dir {
		t.Errorf("target = %+v, %v; want the machine's project %s", p, err, e.p.Dir)
	}
}
