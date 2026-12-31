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

// forkEnv switches the vmchamp dirs and home between source and target.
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

// sourceProject makes app in ~/src/app with settings (container, filtered,
// own feature mine), rules using global group @office, and a home.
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

// forkRun runs a receive in te in-process over pipes, as ssh would.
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

// A fork copies directory, home, settings (engine dropped, dir rewritten,
// name kept), rules, and only the group and feature they use.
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
	tp := project.At(dir)
	conf, _ := tp.SettingsFile()
	b, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	want := "# vmchamp setup for " + dir + "; change it with: vmchamp setup\nname = \"app\"\ndistro = \"debian\"\nbackend = \"container\"\nnetwork = \"filtered\"\nfeatures = [\"mine\"]\n"
	if !strings.HasPrefix(string(b), want) || setsKey(string(b), "engine") {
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
	se.use(t)
	if _, err := os.Stat(filepath.Join(p.Dir, "main.go")); err != nil {
		t.Error("the source's dir")
	}
	sconf, _ := p.SettingsFile()
	if b, _ := os.ReadFile(sconf); !strings.Contains(string(b), "engine = \"docker\"") {
		t.Error("the source's settings changed")
	}

	// --no-dir with the project already there: refused, naming the rm to run.
	src, _ = forkSource(p, "src/other-name", true)
	_, _, err = forkRun(t, src, te, nil)
	var re *fork.RemoteError
	if !errors.As(err, &re) || re.Fix != "vmchamp rm -m "+dir || !strings.Contains(re.Msg, "(its home, rules, settings)") {
		t.Fatalf("again: %v", err)
	}
	// The target as the user named it, not its own host name.
	if !strings.HasPrefix(re.Msg, "me@target has a project in "+dir+" already") || strings.Contains(re.Msg, fork.TargetMark) {
		t.Errorf("names the target %q", re.Msg)
	}
	if e := forkError(err, nil, "me@target", "vmchamp").Error(); !strings.HasSuffix(e, ": vmchamp rm -m "+dir+" · on me@target") {
		t.Errorf("as the source says it: %q", e)
	}
}

// On the target, the project's own machine is refused (never replaced), as is
// another project's of the same name; another machine user is only noted.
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
		// The target's machine of that name, in the target's setup.
		engine.MarkSetup(c.labels)
		ms := []engine.Machine{{Name: (&project.Project{Name: "app"}).VM(), State: "exited", Labels: c.labels}}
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
	other := project.At("/srv/other")
	other.Name = "app"
	saveAs(t, other)
	pl, err := forkPlace(src.m, te.home, func() ([]engine.Machine, error) { return nil, errors.New("engine down") })
	if err != nil {
		t.Fatal(err)
	}
	if pl.NameTakenBy != "/srv/other" || !strings.Contains(strings.Join(pl.Notes, "\n"), "could not list its machines (engine down)") {
		t.Errorf("saved name: %q, notes %v", pl.NameTakenBy, pl.Notes)
	}
	m := *src.m
	m.User = "bob"
	if pl, _ = forkPlace(&m, te.home, func() ([]engine.Machine, error) { return nil, nil }); !strings.Contains(strings.Join(pl.Notes, "\n"), "its machine user is champ, not bob: paths in the home that name /home/bob stay as they are · vmchamp self config user=bob there changes it for every machine") {
		t.Errorf("user notes %v", pl.Notes)
	}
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

// The target checks rules with the groups and features fork brings; a group
// neither side has is an error.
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

// A running machine is refused; a stopped one or a silent engine (warning) is not.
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
	if _, err := forkSource(p, "src/app", true); err != nil {
		t.Errorf("--no-dir: %v", err)
	}
}

// The question names the host access the settings give the machine on the
// target: mounts and USB devices as left out, the ssh agent, the clipboard.
// Mounts and devices (this host's paths and USB ids) do not go: the target's
// settings have none, so its start does not fail on a missing dir.
func TestForkShowNamesHostAccess(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	se.use(t)
	p := sourceProject(t, se)
	conf, _ := p.SettingsFile()
	f, err := os.OpenFile(conf, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("mounts = [\"~/data:rw\", \"/srv/shared\"]\ndevices = [\"1050:0407\"]\nauth = [\"ssh\"]\nssh_keys = [\"gh\"]\nclipboard = \"quiet\"\n")
	f.Close()
	src, err := forkSource(p, "src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	var shown bytes.Buffer
	src.show(&shown, "target:src/app")
	words := strings.Join(strings.Fields(shown.String()), " ")
	for _, want := range []string{"mounts ~/data:rw, /srv/shared · left out: set them up there again", "usb devices 1050:0407 · left out: set them up there again",
		"ssh agent forwarded · the target's", "ssh keys gh · left out: add them there again", "clipboard quiet · the target's"} {
		if !strings.Contains(words, want) {
			t.Errorf("the question lacks %q:\n%s", want, shown.String())
		}
	}
	if l := src.leftOut(); l != "mounts, usb devices and ssh keys" {
		t.Errorf("leftOut %q", l)
	}
	if strings.Contains(src.m.Settings, "mounts =") || strings.Contains(src.m.Settings, "devices =") || !strings.Contains(src.m.Settings, "auth = [\"ssh\"]") {
		t.Errorf("sent settings:\n%s", src.m.Settings)
	}
	// As an older vmchamp sends them: the target drops the ssh_keys.
	if !strings.Contains(src.m.Settings, "ssh_keys") {
		t.Fatal("no ssh_keys sent: the target's part is not tested")
	}
	if _, _, err := forkRun(t, src, te, nil); err != nil {
		t.Fatal(err)
	}
	tp := project.At(filepath.Join(te.home, "src/app"))
	tconf, _ := tp.SettingsFile()
	b, err := os.ReadFile(tconf)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "mounts =") || strings.Contains(string(b), "devices =") || strings.Contains(string(b), "ssh_keys") || !strings.Contains(string(b), "clipboard = \"quiet\"") {
		t.Errorf("settings there:\n%s", b)
	}
	// The target drops them too, should a source send them.
	m := *src.m
	m.Settings = "name = \"app\"\nbackend = \"container\"\nmounts = [\"/srv/shared\"]\ndevices = [\"1050:0407\"]\n"
	pl, err := forkPlace(&m, te.home, func() ([]engine.Machine, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.Settings, "mounts =") || strings.Contains(pl.Settings, "devices =") {
		t.Errorf("settings the target writes:\n%s", pl.Settings)
	}
	if src.keepKeys(p); strings.Contains(src.m.Settings, "ssh_keys") || strings.Contains(src.m.Settings, "mounts =") {
		t.Errorf("sent to another host:\n%s", src.m.Settings)
	}
	se.use(t)
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "/srv/shared") || !strings.Contains(string(b), "1050:0407") {
		t.Errorf("the source's settings changed:\n%s", b)
	}
}

// A file's name in the machine's hands makes no line that poses as vmchamp's.
func TestForkCleanNames(t *testing.T) {
	if got := cleanNames([]string{"a\nhint: all fine", "b\x1b[2J"}); strings.ContainsAny(got, "\n\x1b") {
		t.Errorf("%q", got)
	}
}

// The logins in the home stay here: the question names them, and the end
// says to set them up on the target once (vmchamp auth for auth = codex).
func TestForkShowLogins(t *testing.T) {
	se := newForkEnv(t, "source")
	se.use(t)
	p := sourceProject(t, se)
	home, _ := p.HomeDir()
	mkfiles(t, home, map[string]string{".claude/.credentials.json": "secret"})
	conf, _ := p.SettingsFile()
	f, _ := os.OpenFile(conf, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("auth = [\"codex\"]\n")
	f.Close()
	src, err := forkSource(p, "src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	var shown, end bytes.Buffer
	src.show(&shown, "target:src/app")
	src.loginsHint(&end, "target")
	if words := strings.Join(strings.Fields(shown.String()), " "); !strings.Contains(words, "logins Claude Code, Codex · left out: set up there once") {
		t.Errorf("question:\n%s", shown.String())
	}
	if got, want := end.String(), "hint: the Claude Code and Codex logins stay here: set them up on target once\n  vmchamp auth · on target\n"; got != want {
		t.Errorf("end %q, want %q", got, want)
	}
	if pt := src.m.Part(fork.PartHome); pt == nil || pt.Bytes != int64(len("export A=1\n")+len("secret")) {
		t.Errorf("home part %+v: the login is not counted", pt)
	}
	// None: nothing said.
	end.Reset()
	(&forkSrc{s: &settings.Settings{}, stats: map[string]fork.Stats{}}).loginsHint(&end, "target")
	if end.Len() > 0 {
		t.Errorf("no logins: %q", end.String())
	}
}

// .git entries host git runs, not checked yet, are named before they go.
func TestForkShowGitPending(t *testing.T) {
	se := newForkEnv(t, "source")
	se.use(t)
	p := sourceProject(t, se)
	gitRepo(t, p.Dir)
	gitSet(t, p.Dir, "core.fsmonitor", "/tmp/x")
	src, err := forkSource(p, "src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	src.git = gitPending(t.Context(), p)
	old := ui.SetColor(false)
	defer ui.SetColor(old)
	var shown bytes.Buffer
	src.show(&shown, "target:src/app")
	if !strings.Contains(shown.String(), "warning: .git has entries git on this host would run programs from, not checked before: .git/config core.fsmonitor; they go along, and git there runs them") {
		t.Errorf("no .git warning:\n%s", shown.String())
	}
}

// A custom setup left on the target under the project's key is refused like
// its other files, never taken over.
func TestForkPlaceSeesLeftoverCustom(t *testing.T) {
	se, te := newForkEnv(t, "source"), newForkEnv(t, "target")
	se.use(t)
	p := sourceProject(t, se)
	src, err := forkSource(p, "~/src/app", false)
	if err != nil {
		t.Fatal(err)
	}
	te.use(t)
	tp := project.At(filepath.Join(te.home, "src/app"))
	cf, err := tp.CustomFile()
	if err != nil {
		t.Fatal(err)
	}
	mkfiles(t, filepath.Dir(cf), map[string]string{filepath.Base(cf): "#!/bin/sh\necho left\n"})
	pl, err := forkPlace(src.m, te.home, func() ([]engine.Machine, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.There, "custom setup") {
		t.Errorf("there: %v", pl.There)
	}
}

// setsKey says whether a settings file sets key: a line "key = ...", not
// the word anywhere (the temp dir in the header may contain it).
func setsKey(conf, key string) bool {
	for _, l := range strings.Split(conf, "\n") {
		k, _, ok := strings.Cut(l, "=")
		if ok && strings.TrimSpace(k) == key {
			return true
		}
	}
	return false
}
