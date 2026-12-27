package settings

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// setAll sets KEY=VALUE pairs on s in ApplyOrder, as setup does.
func setAll(s *Settings, h Host, pairs []string) error {
	for _, k := range ApplyOrder() {
		for _, a := range pairs {
			if v, ok := strings.CutPrefix(a, k+"="); ok {
				if err := s.Set(h, k, v); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func templateHost() Host {
	h := Host{CPUs: 16, MemMiB: 65536, VMs: true, Vsock: true, Git: true, GitName: "Me", GitEmail: "me@example.org"}
	h.Features, _ = FeatureChoices()
	return h
}

// A template has the settings of its project but what is that project's or
// the host's, and gives them to another one whatever that has set.
func TestTemplateRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := templateHost()
	src, err := Parse([]byte(`name = "app"
distro = "cachyos"
backend = "vm"
cpus = 6
memory = 6144
disk = 150
nested = true
balloon = false
network = "filtered"
features = ["desktop-gpu", "mise"]
mounts = ["~/dotfiles"]
devices = ["0fcf:1009:A1"]
gpu = "native"
gpu_memory = 4096
clone = true
clone_id = "3f9a12c0"
clipboard = "quiet"
notify = "no"
auth = ["claude", "ssh"]
ssh_keys = ["work"]
git_name = "Me"
git_email = "me@example.org"
`))
	if err != nil {
		t.Fatal(err)
	}
	const rules = "# mine\nallow name/https *.example.com:@https  # it's 'C:\\x' \"q\"\n\ndeny ip/tcp @lan:22\n"
	b := NewTemplate("web", "for the web", src, rules).Format()
	for _, no := range []string{"dotfiles", "0fcf", "3f9a12c0", "work\"", "example.org", "ssh", "\nname", "engine"} {
		if strings.Contains(string(b), no) {
			t.Errorf("the template has %q:\n%s", no, b)
		}
	}
	tpl, err := ParseTemplate("web", b)
	if err != nil {
		t.Fatalf("%v:\n%s", err, b)
	}
	if tpl.Rules != rules || tpl.Summary != "for the web" {
		t.Errorf("rules %q, summary %q", tpl.Rules, tpl.Summary)
	}
	for _, from := range []Settings{
		Defaults(h),
		{Backend: engine.BackendContainer, Distro: "fedora", Network: "internet", Features: "podman", NoSudo: true, Balloon: true},
	} {
		from.Name, from.Mounts = "other", "~/x"
		s := from
		if err := setAll(&s, h, tpl.Pairs(nil)); err != nil {
			t.Fatal(err)
		}
		want := *src
		want.Name, want.Mounts, want.Devices, want.CloneID, want.SSHKeys = "other", "~/x", "", "", nil
		want.Auth = []string{"claude"}
		want.GitName, want.GitEmail, want.Timezone, want.Locale = s.GitName, s.GitEmail, s.Timezone, s.Locale
		if !s.Equal(want) {
			t.Errorf("applied:\n%+v\nwant\n%+v", s, want)
		}
		if ks := TemplateChanges(tpl, &from, &s); !slices.Contains(ks, "distro") || slices.Contains(ks, "name") || slices.Contains(ks, "git_name") {
			t.Errorf("changes %q", ks)
		}
	}
}

// KEY=VALUE wins over the template; what only goes with the replaced value
// is left out.
func TestTemplatePairs(t *testing.T) {
	tpl, err := ParseTemplate("x", []byte("backend = \"vm\"\ncpus = 2\nmemory = 1536\ndisk = 50\ngpu = \"native\"\ngpu_memory = 2048\nnetwork = \"closed\"\nfeatures = []\n"))
	if err != nil {
		t.Fatal(err)
	}
	for over, want := range map[string]string{
		"":                  "backend=vm cpus=2 memory=1536M disk=50G network=closed features= gpu=native gpu_memory=2048M",
		"cpus=4":            "backend=vm memory=1536M disk=50G network=closed features= gpu=native gpu_memory=2048M cpus=4",
		"gpu=off":           "backend=vm cpus=2 memory=1536M disk=50G network=closed features= gpu=off",
		"backend=container": "network=closed features= backend=container",
		"backend=vm":        "cpus=2 memory=1536M disk=50G network=closed features= gpu=native gpu_memory=2048M backend=vm",
	} {
		if got := strings.Join(tpl.Pairs(strings.Fields(over)), " "); got != want {
			t.Errorf("%q: %s, want %s", over, got, want)
		}
	}
}

func TestParseTemplateErrors(t *testing.T) {
	for in, want := range map[string]string{
		"name = \"x\"\n":                                   "line 1: name: not in a template: each project has its own",
		"cpus = 2\nmounts = [\"~/x\"]\n":                   "line 2: mounts: not in a template",
		"devices = [\"0fcf:1009\"]\n":                      "not in a template",
		"ssh_keys = [\"a\"]\n":                             "not in a template",
		"git_name = \"x\"\n":                               "not in a template",
		"engine = \"docker\"\n":                            "unknown key",
		"template = \"x\"\n":                               "unknown key",
		"auth = [\"ssh\"]\n":                               "ssh is not in a template",
		"cpus = \"2\"\n":                                   "want a whole number",
		"cpus = 0\n":                                       "less than 1",
		"backend = \"qemu\"\n":                             "not a backend",
		"distro = \"beos\"\n":                              "not a known Linux",
		"network = \"internet-until-stop\"\n":              "not a network",
		"features = [\"A b\"]\n":                           "not a feature name",
		"summary = \"a\\nb\"\n":                            "one line",
		"summary = \"" + strings.Repeat("x", 101) + "\"\n": "at most 100",
		"rules = [\"allow\"]\n":                            "want a string",
		"[rules]\nx = 1\n":                                 "want a string",
		"rules = \"\xff\"\n":                               "UTF-8",
	} {
		if _, err := ParseTemplate("x", []byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}

// Every template vmchamp ships reads, has a summary and goes on a host
// that has all; without a GPU or vms gpu-desktop is refused.
func TestShippedTemplates(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ts, errs := Templates()
	if len(errs) > 0 || len(ts) != 1 || ts[0].Name != "gpu-desktop" {
		t.Fatalf("%v %v", ts, errs)
	}
	h := templateHost()
	for _, tpl := range ts {
		s := Defaults(h)
		if err := setAll(&s, h, tpl.Pairs(nil)); err != nil {
			t.Errorf("%s: %v", tpl.Name, err)
		}
		if err := s.SaveMisfit(h); err != nil || tpl.Summary == "" || tpl.Path != "" {
			t.Errorf("%s: %v %+v", tpl.Name, err, tpl)
		}
	}
	defer func(f func() string) { noGPU = f }(noGPU)
	noGPU = func() string { return "no AMD GPU" }
	s := Defaults(h)
	if err := setAll(&s, h, ts[0].Pairs(nil)); err == nil || !strings.Contains(err.Error(), "no AMD GPU") {
		t.Errorf("no GPU: %v", err)
	}
	h.VMs = false
	s = Defaults(h)
	if err := setAll(&s, h, ts[0].Pairs(nil)); err == nil || !strings.Contains(err.Error(), "backend: vm is not available") {
		t.Errorf("no vms: %v", err)
	}
}

// The user's templates: broken ones, a name of vmchamp's and a bad name
// are errors; the others load.
func TestUserTemplates(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, err := project.TemplatesDir()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "dir.toml"), 0o700)
	for n, b := range map[string]string{
		"web.toml": "network = \"closed\"\n", "bad.toml": "cpus = x\n", "gpu-desktop.toml": "cpus = 1\n",
		"Upper.toml": "", ".web.toml.123": "", "README": "", "big.toml": strings.Repeat("#", maxTemplate+1),
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ts, errs := Templates()
	var names, msgs []string
	for _, x := range ts {
		names = append(names, x.Name)
	}
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	if !slices.Equal(names, []string{"web", "gpu-desktop"}) || len(errs) != 5 {
		t.Errorf("templates %q, errors %q", names, msgs)
	}
	for _, want := range []string{"bad.toml: line 1", "gpu-desktop is not used", "\"Upper\" is not a name", "big.toml: larger", "dir.toml: not a file"} {
		if !strings.Contains(strings.Join(msgs, "\n"), want) {
			t.Errorf("no %q in %q", want, msgs)
		}
	}
	if x, err := LoadTemplate("gpu-desktop"); err != nil || x.Path != "" {
		t.Errorf("gpu-desktop: %+v %v", x, err)
	}
	for _, n := range []string{"", "nope", "../web", "a/b"} {
		if _, err := LoadTemplate(n); err != ErrNoTemplate {
			t.Errorf("%q: %v", n, err)
		}
	}
}

// The settings keep the template's name, among vmchamp's own keys.
func TestSettingsTemplateKey(t *testing.T) {
	s, err := Parse([]byte("backend = \"container\"\ntemplate = \"web\"\n"))
	if err != nil || s.Template != "web" {
		t.Fatalf("%+v %v", s, err)
	}
	if out := string(s.Format("/p")); !strings.Contains(out, managedComment+"\ntemplate = \"web\"\n") {
		t.Errorf("format:\n%s", out)
	}
	if _, err := Parse([]byte("backend = \"container\"\ntemplate = \"a b\"\n")); err == nil {
		t.Error("a b taken")
	}
	if err := s.Set(Host{}, "template", "x"); err == nil {
		t.Error("setup template=x taken")
	}
}

// FuzzParseTemplate: a template ParseTemplate takes, Format writes so that
// it reads back the same, rules and all, and holds no key of a project.
func FuzzParseTemplate(f *testing.F) {
	for _, s := range []string{
		"summary = \"x\"\nbackend = \"vm\"\ncpus = 2\nfeatures = [\"mise\"]\nrules = '''\nallow name/https a.b:443 # x\n'''\n",
		"network = \"filtered\"\nauth = [\"claude\"]\nrules = \"a''''b\x01\\r\\n\"\n",
		"gpu = \"off\"\nsudo = false\nrules = \"no newline\"\n",
		"name = \"x\"\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		x, err := ParseTemplate("t", b)
		if err != nil {
			return
		}
		out := x.Format()
		y, err := ParseTemplate("t", out)
		if err != nil {
			t.Fatalf("took %q, its Format %q not: %v", b, out, err)
		}
		if y.Rules != x.Rules || y.Summary != x.Summary {
			t.Fatalf("%q: %+v, read back %+v", b, x, y)
		}
		if !slices.Equal(slices.Sorted(maps.Keys(x.keys)), slices.Sorted(maps.Keys(y.keys))) {
			t.Fatalf("%q: keys %v, read back %v", b, x.keys, y.keys)
		}
		for k := range x.keys {
			if notInTemplate[k] != "" || managedKeys[k] {
				t.Fatalf("%q: has %s", b, k)
			}
		}
		if out2 := y.Format(); string(out2) != string(out) {
			t.Fatalf("Format not stable:\n%s\n%s", out, out2)
		}
	})
}
