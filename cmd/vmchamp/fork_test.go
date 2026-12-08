package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestSplitTarget(t *testing.T) {
	for in, want := range map[string][2]string{
		"me@desktop:~/src/app": {"me@desktop", "~/src/app"},
		"desktop:src/app":      {"desktop", "src/app"},
		"desktop:":             {"desktop", ""},
		"desktop:/a:b":         {"desktop", "/a:b"},
		"[::1]:/srv/app":       {"::1", "/srv/app"},
		"me@[fe80::1]:x":       {"me@fe80::1", "x"},
	} {
		h, d, err := splitTarget(in)
		if err != nil || h != want[0] || d != want[1] {
			t.Errorf("splitTarget(%q) = %q, %q, %v", in, h, d, err)
		}
	}
	for _, in := range []string{"desktop", "./x:y", "-oProxyCommand=x:y", ":x", "me@:x", "[::1]/x", "a b:x", "me@:"} {
		if h, d, err := splitTarget(in); err == nil {
			t.Errorf("splitTarget(%q) = %q, %q", in, h, d)
		}
	}
}

// env switches the vmchamp dirs (and the host user's home) between a
// source and a target, both under one temp dir.
type forkEnv struct{ root, home string }

func newForkEnv(t *testing.T, name string) forkEnv {
	root := filepath.Join(t.TempDir(), name)
	e := forkEnv{root: root, home: filepath.Join(root, "home")}
	for _, d := range []string{"config", "data", "cache", "home/src"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e forkEnv) use(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(e.root, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(e.root, "cache"))
}

func mkfiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const forkFeature = "summary = \"mine\"\n\n[packages]\ndefault = [\"jq\"]\n"

// sourceProject makes, in e (in use), a project app in ~/src/app with
// settings (container, filtered, the user's own feature mine), rules
// that use the global group @office, and a home.
func sourceProject(t *testing.T, e forkEnv) *project.Project {
	p := project.At(filepath.Join(e.home, "src/app"))
	mkfiles(t, p.Dir, map[string]string{"main.go": "package main\n", ".git/HEAD": "ref: refs/heads/main\n"})
	conf, _ := p.SettingsFile()
	mkfiles(t, filepath.Dir(conf), map[string]string{
		filepath.Base(conf): "# vmchamp setup for " + p.Dir + "; change it with: vmchamp setup\nname = \"app\"\ndistro = \"debian\"\nbackend = \"container\"\nengine = \"docker\"\nengine_host = \"unix:///run/docker.sock\"\nnetwork = \"filtered\"\nfeatures = [\"mine\"]\n",
	})
	rules, _ := p.RulesFile()
	mkfiles(t, filepath.Dir(rules), map[string]string{filepath.Base(rules): "allow name/https @office:@https\n"})
	gf, _ := project.GroupsFile()
	mkfiles(t, filepath.Dir(gf), map[string]string{"groups": "group @office\n  include office.example.com\n\ngroup @unused\n  include x.example.com\n"})
	fd, _ := project.FeaturesDir()
	mkfiles(t, fd, map[string]string{"mine.toml": forkFeature, "other.toml": forkFeature})
	home, _ := p.HomeDir()
	mkfiles(t, home, map[string]string{".bashrc": "export A=1\n", ".ssh/id_ed25519": "secret"})
	p.Name = "app"
	return p
}

// forkRun sends src to a receive in the target env te, in-process over
// pipes (as ssh would carry them), machines the target's.
func forkRun(t *testing.T, src *forkSrc, te forkEnv, machines []engine.Machine) (fork.Reply, []string, error) {
	t.Helper()
	te.use(t)
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := fork.Receive(toT, fromT, "test", func(m *fork.Manifest) (*fork.Place, error) {
			return forkPlace(m, te.home, func() ([]engine.Machine, error) { return machines, nil })
		})
		toT.CloseWithError(errors.New("target gone"))
		fromT.Close()
		done <- err
	}()
	var notes []string
	m := *src.m
	r, err := fork.Send(toS, fromS, &m, "me@target", src.trees, func(r fork.Reply) { notes = r.Notes }, nil)
	fromS.Close()
	<-done
	return r, notes, err
}

// A fork from one set of vmchamp dirs to another: the directory, the
// home, the settings (the engine dropped, the dir rewritten, the name
// kept), the rules, the group and feature they use (not the others).
func TestForkInProcess(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	se.use(t)
	p := sourceProject(t, se)
	src, err := forkSource(p, "src/other-name", false)
	if err != nil {
		t.Fatal(err)
	}
	var shown bytes.Buffer
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	src.show(&shown, "target:src/other-name")
	for _, want := range []string{"app to target:src/other-name", "project     " + p.Dir, "goes along", "ssh keys, tokens and shell history in it go too",
		"settings    container · network filtered", "groups      @office · global, added there", "features    mine · yours, added there"} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("the question lacks %q:\n%s", want, shown.String())
		}
	}
	r, notes, err := forkRun(t, src, te, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(te.home, "src/other-name")
	if r.Dir != dir || !slices.Contains(notes, "adds the global group @office") || !slices.Contains(notes, "adds your feature mine") {
		t.Errorf("reply %+v, notes %v", r, notes)
	}
	// The target's own files, by its key.
	tp := project.At(dir)
	conf, _ := tp.SettingsFile()
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	want := "# vmchamp setup for " + dir + "; change it with: vmchamp setup\nname = \"app\"\ndistro = \"debian\"\nbackend = \"container\"\nnetwork = \"filtered\"\nfeatures = [\"mine\"]\n"
	if !strings.HasPrefix(string(b), want) || strings.Contains(string(b), "engine") {
		t.Errorf("settings there:\n%s\nwant\n%s(and no engine)", b, want)
	}
	rules, _ := tp.RulesFile()
	if b, _ := os.ReadFile(rules); string(b) != "allow name/https @office:@https\n" {
		t.Errorf("rules there %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "main.go")); string(b) != "package main\n" {
		t.Error("the project's files")
	}
	home, _ := tp.HomeDir()
	if b, _ := os.ReadFile(filepath.Join(home, ".ssh/id_ed25519")); string(b) != "secret" {
		t.Error("the home's files")
	}
	gf, _ := project.GroupsFile()
	if b, _ := os.ReadFile(gf); !strings.Contains(string(b), "group @office") || strings.Contains(string(b), "@unused") {
		t.Errorf("groups there:\n%s", b)
	}
	fd, _ := project.FeaturesDir()
	if _, err := os.Stat(filepath.Join(fd, "other.toml")); err == nil {
		t.Error("a feature the settings do not use went")
	}
	// The source stays as it was.
	se.use(t)
	if _, err := os.Stat(filepath.Join(p.Dir, "main.go")); err != nil {
		t.Error("the source's dir")
	}
	sconf, _ := p.SettingsFile()
	if b, _ := os.ReadFile(sconf); !strings.Contains(string(b), "engine = \"docker\"") {
		t.Error("the source's settings changed")
	}

	// Again, with --no-dir: the project is there now, refused, with the
	// rm to run there.
	src, _ = forkSource(p, "src/other-name", true)
	_, _, err = forkRun(t, src, te, nil)
	var re *fork.RemoteError
	if !errors.As(err, &re) || re.Fix != "vmchamp rm "+dir || !strings.Contains(re.Msg, "(its home, rules, settings)") {
		t.Fatalf("again: %v", err)
	}
	// The target as the user named it (Send's), not its own host name.
	if !strings.HasPrefix(re.Msg, "me@target has the project app already") || strings.Contains(re.Msg, fork.TargetMark) {
		t.Errorf("names the target %q", re.Msg)
	}
	if e := forkError(err, nil, "me@target", "vmchamp").Error(); !strings.HasSuffix(e, ": vmchamp rm "+dir+" · on me@target") {
		t.Errorf("as the source says it: %q", e)
	}
}

// The target's machines: the project's own there is refused (vmchamp rm
// first, never replaced), another project's of the name too; another
// machine user is only noted.
func TestForkPlaceMachines(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	se.use(t)
	p := sourceProject(t, se)
	src, err := forkSource(p, "~/src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(te.home, "src/app")
	te.use(t)
	for _, c := range []struct {
		name   string
		labels map[string]string
		there  []string
		taken  string
	}{
		{"own", map[string]string{engine.ProjectLabel: dir}, []string{"machine"}, ""},
		{"another's", map[string]string{engine.ProjectLabel: "/srv/other"}, nil, "/srv/other"},
		{"scratch", map[string]string{engine.ScratchLabel: "true"}, nil, "scratch"},
	} {
		ms := []engine.Machine{{Name: "vmchamp-app", State: "exited", Labels: c.labels}}
		pl, err := forkPlace(src.m, te.home, func() ([]engine.Machine, error) { return ms, nil })
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(pl.There, c.there) || pl.NameTakenBy != c.taken {
			t.Errorf("%s: there %v, taken by %q", c.name, pl.There, pl.NameTakenBy)
		}
		_, err = fork.Check(src.m, pl, func(string) int64 { return 0 })
		if err == nil {
			t.Errorf("%s: not refused", c.name)
		}
	}
	// Saved settings of another project with the name.
	other := project.At("/srv/other")
	other.Name = "app"
	saveAs(t, other)
	pl, err := forkPlace(src.m, te.home, func() ([]engine.Machine, error) { return nil, errors.New("engine down") })
	if err != nil {
		t.Fatal(err)
	}
	if pl.NameTakenBy != "/srv/other" || !strings.Contains(strings.Join(pl.Notes, "\n"), "could not list all machines here (engine down)") {
		t.Errorf("saved name: %q, notes %v", pl.NameTakenBy, pl.Notes)
	}
	// Another machine user there: a note, nothing refused for it.
	m := *src.m
	m.User = "bob"
	if pl, _ = forkPlace(&m, te.home, func() ([]engine.Machine, error) { return nil, nil }); !strings.Contains(strings.Join(pl.Notes, "\n"), "the machine user here is champ, not bob: the home is mounted at /home/champ, paths in it that name /home/bob stay as they are. vmchamp self config user=bob makes bob the user of every machine here: the first start of app builds its machine so, and the next start of each other machine asks to replace it") {
		t.Errorf("user notes %v", pl.Notes)
	}
	// Settings that do not read there; a directory that cannot be one.
	m = *src.m
	m.Settings = "backend = \"container\"\nnew_key=1\n"
	if _, err := forkPlace(&m, te.home, nil); err == nil || !strings.Contains(err.Error(), "the settings do not fit "+fork.TargetMark) {
		t.Errorf("settings: %v", err)
	}
	m = *src.m
	m.Dir = "~"
	if _, err := forkPlace(&m, te.home, nil); err == nil {
		t.Error("the home as the project's directory")
	}
}

// The rules as the target reads them: with the groups and features
// fork adds there, a group neither side has is an error, as bad as on
// the source.
func TestForkRulesErrors(t *testing.T) {
	te := newForkEnv(t, "target")
	te.use(t)
	gf, _ := project.GroupsFile()
	fd, _ := project.FeaturesDir()
	feature := "summary = \"x\"\n\n[packages]\ndefault = [\"jq\"]\n\n[filter]\ngroups = { hub = [\"hub.example\"] }\n"
	rules := "allow name/https @office:@https\nallow name/https @hub:443\n"
	if _, err := guest.ParseFeature("hubby", []byte(feature)); err != nil {
		t.Fatal(err)
	}
	s, err := settings.Parse([]byte("distro = \"debian\"\nbackend = \"container\"\nnetwork = \"filtered\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if errs := forkRulesErrors(rules, s, gf, fd, nil, nil); len(errs) != 2 {
		t.Errorf("without the groups: %v", errs)
	}
	office, err := fork.PlanGroups("group @office\n  include o.example\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if errs := forkRulesErrors(rules, s, gf, fd, office.Add, map[string]string{"hubby": feature}); len(errs) != 0 {
		t.Errorf("with them: %v", errs)
	}
}

// A running machine is refused; one that is stopped, or an engine that
// does not answer (a warning), is not.
func TestForkStopped(t *testing.T) {
	p := &project.Project{Name: "app", Dir: "/src/app"}
	if err := forkStopped(io.Discard, p, &engine.Machine{State: "running"}, nil); err == nil || !strings.Contains(err.Error(), "app is running") {
		t.Errorf("running: %v", err)
	}
	if err := forkStopped(io.Discard, p, &engine.Machine{State: "exited"}, nil); err != nil {
		t.Errorf("stopped: %v", err)
	}
	var w bytes.Buffer
	if err := forkStopped(&w, p, nil, errors.New("no engine")); err != nil || !strings.Contains(w.String(), "cannot tell whether app runs") {
		t.Errorf("engine down: %v %q", err, w.String())
	}
}

// What the source cannot read is refused before anything goes.
func TestForkSourceUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	se := newForkEnv(t, "source")
	se.use(t)
	p := sourceProject(t, se)
	locked := filepath.Join(p.Dir, "root-made")
	mkfiles(t, p.Dir, map[string]string{"root-made": "x"})
	os.Chmod(locked, 0)
	if _, err := forkSource(p, "src/app", false); err == nil || !strings.Contains(err.Error(), "root-made") {
		t.Errorf("unreadable: %v", err)
	}
	// With --no-dir the directory is not read.
	if _, err := forkSource(p, "src/app", true); err != nil {
		t.Errorf("--no-dir: %v", err)
	}
}
