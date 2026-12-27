package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// templateProjects are an isolated setup with project a, saved as the
// template web (a container, filtered, with rules of its own), and an
// empty project b.
func templateProjects(t *testing.T) (a, b *project.Project) {
	t.Helper()
	a = isolatedProject(t)
	b = project.At(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+t.TempDir()+"/none.sock")
	writeSettingsText(t, a, "backend = \"container\"\nnetwork = \"filtered\"\nfeatures = [\"build\"]\nmounts = [\"~/x\"]\nauth = [\"ssh\"]\nssh_keys = [\"k\"]\n")
	groups, _ := project.GroupsFile()
	if err := os.WriteFile(groups, []byte("group @office\n  include office.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, r := range [][]string{{"--note", "code", "allow", "name/https", "github.com:@https"}, {"allow", "name/https", "@office:@https"}} {
		if _, errOut, code := runMain(t, append([]string{"filter", "add", "-m", a.Dir}, r...)...); code != 0 {
			t.Fatalf("filter add %q: %s", r, errOut)
		}
	}
	// Until the stop: not the project's for good.
	path, _ := a.RulesFile()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("allow name/https once.example.com:@https  # asked by a · until stop\n")
	f.Close()
	out, errOut, code := runMain(t, "setup", "-m", a.Dir, "--save", "web")
	if code != 0 {
		t.Fatalf("--save: %d %s", code, errOut)
	}
	wantSaid(t, "--save", out, "saved template web · network filtered, 2 rules · ", "web.toml",
		"hint: not in the template, as they are of this project or host: mounts, ssh keys\n")
	return a, b
}

func writeSettingsText(t *testing.T, p *project.Project, text string) {
	t.Helper()
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rulesFileText(t *testing.T, p *project.Project) string {
	t.Helper()
	_, b, err := readRulesFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const webRules = "allow name/https github.com:@https  # code\nallow name/https @office:@https\n"

// setup --save, then --from in another project: its settings and, in a new
// rules file, its rules as written.
func TestTemplateSaveFrom(t *testing.T) {
	_, b := templateProjects(t)
	tpl, err := settings.LoadTemplate("web")
	if err != nil || tpl.Rules != webRules {
		t.Fatalf("%+v, %v", tpl, err)
	}
	if fi, err := os.Stat(tpl.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	out, errOut, _ := runMain(t, "setup", "-m", b.Dir, "--from", "web", "--yes", "clipboard=no")
	wantSaid(t, "--from", out, "  from template web · network filtered, 2 rules\n", "added 2 rules from template web")
	s, err := settingsOf(b)
	if err != nil || s == nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if s.Template != "web" || s.Network != "filtered" || s.Features != "build" || s.Clipboard != settings.ClipboardNo || s.Mounts != "" || len(s.Auth) != 0 {
		t.Errorf("settings %+v", s)
	}
	if got := rulesFileText(t, b); !strings.HasSuffix(got, "\n# From the template web.\n"+webRules) || !strings.HasPrefix(got, "# What the machine") {
		t.Errorf("rules:\n%s", got)
	}
	// Saved again from there, the rules are the same.
	if _, errOut, code := runMain(t, "setup", "-m", b.Dir, "--save", "web2"); code != 0 {
		t.Fatal(errOut)
	}
	if tpl, err := settings.LoadTemplate("web2"); err != nil || tpl.Rules != webRules {
		t.Errorf("web2: %+v %v", tpl, err)
	}
	if out, _, _ := runMain(t, "unattended", "status", "-m", b.Dir); !strings.Contains(out, "\"template\": \"web\"") {
		t.Errorf("unattended status:\n%s", out)
	}
}

// A project with rules keeps them, with one hint; none when it has them all.
func TestTemplateKeepsRules(t *testing.T) {
	a, b := templateProjects(t)
	path, _ := b.RulesFile()
	const own = "deny ip/tcp @lan:22\n"
	if err := os.WriteFile(path, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, _ := runMain(t, "setup", "-m", b.Dir, "--from", "web", "-y")
	wantSaid(t, "--from", out, "2 rules not added", " keeps its own network rules", "vmchamp filter add")
	if got := rulesFileText(t, b); got != own {
		t.Errorf("rules changed:\n%s", got)
	}
	out, _, _ = runMain(t, "setup", "-m", a.Dir, "--from", "web", "-y")
	if strings.Contains(out, "keeps its own") || strings.Contains(out, "not added") || !strings.Contains(out, "changes auth") {
		t.Errorf("on its own project:\n%s", out)
	}
	if s, _ := settingsOf(a); s == nil || s.Mounts != "~/x" {
		t.Errorf("mounts gone: %+v", s)
	}
}

// What does not fit is refused before anything is saved.
func TestTemplateRefused(t *testing.T) {
	_, b := templateProjects(t)
	dir, _ := project.TemplatesDir()
	for n, text := range map[string]string{
		"gone":   "backend = \"container\"\nfeatures = [\"nosuch\"]\n",
		"clone":  "backend = \"container\"\nclone = true\n",
		"vmonly": "backend = \"container\"\nfeatures = [\"docker\"]\n",
		"broken": "cpus = x\n",
		"rule":   "backend = \"container\"\nrules = \"allow all\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, n+".toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	groups, _ := project.GroupsFile()
	os.Remove(groups)
	for _, c := range []struct {
		args string
		code int
		want string
		list bool // the templates are listed
	}{
		{"setup --from web -y", 1, "template web: rules: line 2: allow name/https @office:@https: @office: no such group", false},
		{"setup --from gone -y", 1, "template gone: no feature nosuch", false},
		{"setup --from clone -y", 1, "(it fits with clone=false)", false},
		{"setup --from vmonly -y", 1, "template vmonly: feature docker does not fit a container", false},
		{"setup --from broken -y", 1, "broken.toml: line 1", false},
		{"setup --from rule -y", 1, "template rule: rules: line 1", false},
		{"setup --from web", 1, "--from web --yes", false},
		{"setup --from nope -y", 2, "no template \"nope\"", true},
		{"setup --from", 2, "--from needs the name of a template", true},
		{"setup --from -y", 2, "--from needs the name of a template", true},
		{"setup --from cpus=2", 2, "--from needs the name of a template", true},
		{"start -d --from", 2, "--from needs the name of a template", true},
		{"start -d --from nope", 2, "no template \"nope\"", true},
		{"scratch -d -m toy --from nope", 2, "no template \"nope\"", true},
		{"start -d --from vmonly", 1, "--from vmonly -d -y", false},
		{"setup --from clone network=internet-until-stop", 2, "does not go with --from", false},
		{"setup --save x --from web", 2, "--save saves the settings as they are", false},
		{"setup --save x cpus=2", 2, "--save saves the settings as they are", false},
		{"setup --save x", 1, "has no settings yet", false},
		{"setup --save gpu-desktop", 1, "is a template of vmchamp", false},
		{"setup --save A/b", 2, "is no name for a template", false},
	} {
		args := strings.Fields(c.args)
		if args[0] != "scratch" {
			args = append([]string{args[0], "-m", b.Dir}, args[1:]...)
		}
		_, errOut, code := runMain(t, args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: %d, want %d %q:\n%s", c.args, code, c.code, c.want, errOut)
		}
		if c.list {
			wantSaid(t, c.args, errOut, "  web ", "  gpu-desktop ", "broken.toml", "hint: gone does not fit this host: no feature nosuch")
		}
		if s, _ := settingsOf(b); s != nil {
			t.Fatalf("%s: settings saved", c.args)
		}
		if rulesFileText(t, b) != "" {
			t.Fatalf("%s: rules saved", c.args)
		}
	}
}

// An existing template is replaced only with --yes (or the answer); its
// summary stays. Rules with errors make none.
func TestTemplateSaveAgain(t *testing.T) {
	a, _ := templateProjects(t)
	tpl, err := settings.LoadTemplate("web")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(tpl.Path)
	mine := strings.Replace(string(b), "settings of "+a.Name, "my web work", 1)
	os.WriteFile(tpl.Path, []byte(mine), 0o600)
	if _, errOut, code := runMain(t, "setup", "-m", a.Dir, "--save", "web"); code != 1 || !strings.Contains(errOut, "--save web --yes") {
		t.Errorf("again: %d %s", code, errOut)
	}
	if out, errOut, code := runMain(t, "setup", "-m", a.Dir, "--save", "web", "-y"); code != 0 {
		t.Errorf("--yes: %s%s", out, errOut)
	}
	if got, _ := os.ReadFile(tpl.Path); string(got) != mine {
		t.Errorf("file:\n%s\nwant\n%s", got, mine)
	}
	path, _ := a.RulesFile()
	os.WriteFile(path, []byte("allow all\n"), 0o600)
	if _, errOut, code := runMain(t, "setup", "-m", a.Dir, "--save", "new"); code != 1 || !strings.Contains(errOut, "have errors") {
		t.Errorf("bad rules: %d %s", code, errOut)
	}
}

// start --from is only for a machine without settings.
func TestStartFromSaved(t *testing.T) {
	a, _ := templateProjects(t)
	_, errOut, code := runMain(t, "start", "-d", "-m", a.Dir, "--from", "web", "clipboard=no")
	if code != 1 || !strings.Contains(errOut, "has settings already, --from sets only") || !strings.Contains(errOut, "vmchamp setup -m "+a.Dir+" --from web clipboard=no") {
		t.Errorf("%d %s", code, errOut)
	}
}

// ownRules drops what vmchamp writes into a new rules file, also an older
// vmchamp's, and keeps the user's comments.
func TestOwnRules(t *testing.T) {
	p := isolatedProject(t)
	head := rulesTemplate(p)
	const rule = "allow name/https a.example:443"
	for in, want := range map[string]string{
		"":                                "",
		head:                              "",
		head + "\n# mine\n" + rule + "\n": "# mine\n" + rule + "\n",
		head + "# mine\n" + rule + "\n":   "# mine\n" + rule + "\n",
		strings.Replace(head, "\n#\n", "\n# @old  a group of an older one\n#\n", 1) + rule: rule + "\n",
		"# From the template web.\n" + rule + "\n\n# b\n":                                  rule + "\n\n# b\n",
		"# mine\r\n" + rule + "  # x\r\n":                                                  "# mine\n" + rule + "  # x\n",
		rule + "  # asked by app · until stop\nallow ip/icmp @internet\n":                  "allow ip/icmp @internet\n",
	} {
		if got := ownRules(p, []byte(in)); got != want {
			t.Errorf("%.60q: %q, want %q", in, got, want)
		}
	}
}

// The values of --from and --save complete with their summaries; --save
// only the user's own.
func TestTemplateCompletion(t *testing.T) {
	a, _ := templateProjects(t)
	complete := func(f func(w *strings.Builder)) []string {
		var b strings.Builder
		f(&b)
		return strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	}
	own := "web\tsettings of " + a.Name
	for _, words := range [][]string{{"--from", ""}, {"cpus=2", "--from", ""}, {"-m", a.Dir, "--from", ""}} {
		got := complete(func(w *strings.Builder) { setupComplete(t.Context(), w, words) })
		if len(got) != 2 || got[0] != own || !strings.HasPrefix(got[1], "gpu-desktop\t") {
			t.Errorf("setup %q: %q", words, got)
		}
	}
	if got := complete(func(w *strings.Builder) { setupComplete(t.Context(), w, []string{"--save", ""}) }); !slices.Equal(got, []string{own}) {
		t.Errorf("--save: %q", got)
	}
	for _, scratch := range []bool{false, true} {
		if got := complete(func(w *strings.Builder) { startComplete(scratch)(t.Context(), w, []string{"--from", "w"}) }); !slices.Equal(got, []string{own}) {
			t.Errorf("start (scratch %v): %q", scratch, got)
		}
	}
}
