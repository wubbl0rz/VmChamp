package mounts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Entry
		err  string
	}{
		{"~/dotfiles", Entry{Path: "~/dotfiles"}, ""},
		{" ~/ai/skills:rw ", Entry{Path: "~/ai/skills", RW: true}, ""},
		{"~/a/../b/:ro", Entry{Path: "~/b"}, ""},
		{"/srv/data/", Entry{Path: "/srv/data"}, ""},
		{"~", Entry{Path: "~"}, ""},
		{"~/", Entry{Path: "~"}, ""},
		{"~/..", Entry{Path: "~"}, ""}, // cleaned below ~, not above it
		{"dotfiles", Entry{}, "absolute"},
		{"~user/x", Entry{}, "absolute"},
		{"", Entry{}, "empty"},
		{":rw", Entry{}, "empty"},
		{"~/a b", Entry{}, "no"},
		{"/a:b", Entry{}, "no"},
		{"/a\nb", Entry{}, "no"},
		{`/a"b`, Entry{}, "no"},
	} {
		got, err := Parse(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("Parse(%q) = %v, %v; want error with %q", c.in, got, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
}

func TestParseList(t *testing.T) {
	es, err := ParseList(" ~/dotfiles, ~/ai/skills:rw ,, /srv/x")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatList(es); got != "~/dotfiles,~/ai/skills:rw,/srv/x" {
		t.Errorf("FormatList = %q", got)
	}
	if _, err := ParseList("~/a, ~/a:rw"); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a path twice: %v", err)
	}
	if es, err := ParseList(""); err != nil || len(es) != 0 {
		t.Errorf("empty: %v %v", es, err)
	}
}

// testEnv is a home with the usual dirs, vmchamp's dirs in it, and a
// project.
func testEnv(t *testing.T) Env {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home", "u")
	for _, d := range []string{".ssh", ".gnupg", ".minisign", ".claude/skills", ".config/nvim", ".config/vmchamp",
		".cache/vmchamp", ".local/share/vmchamp/home/m", "src/app/sub", "dotfiles", "ai/skills"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "srv", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Env{
		Home: home, Project: filepath.Join(home, "src", "app"),
		Own: []string{filepath.Join(home, ".config/vmchamp"), filepath.Join(home, ".cache/vmchamp"), filepath.Join(home, ".local/share/vmchamp")},
	}
}

func TestResolveTargets(t *testing.T) {
	env := testEnv(t)
	m, err := Resolve(Entry{Path: "~/ai/skills", RW: true}, env)
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(env.Home, "ai/skills")
	if m.Guest != HostRoot+host || m.Host != host || m.Warning != "" {
		t.Errorf("~/ai/skills: %+v", m)
	}
	if m.Volume() != host+":"+HostRoot+host {
		t.Errorf("rw volume %q", m.Volume())
	}
	srv := filepath.Join(filepath.Dir(filepath.Dir(env.Home)), "srv", "data")
	m, err = Resolve(Entry{Path: srv}, env)
	if err != nil {
		t.Fatal(err)
	}
	if m.Guest != HostRoot+srv || m.Volume() != srv+":"+HostRoot+srv+":ro" {
		t.Errorf("srv: %+v %q", m, m.Volume())
	}
	// No warning: a dir in ~/.claude and ~/.config, one holding the project.
	for _, p := range []string{"~/.claude/skills", "~/.config/nvim", "~/src"} {
		if m, err := Resolve(Entry{Path: p}, env); err != nil || m.Warning != "" {
			t.Errorf("%s: %v %q", p, err, m.Warning)
		}
	}
}

// Sensitive dirs: mounted, with a warning naming what they are.
func TestResolveSensitive(t *testing.T) {
	env := testEnv(t)
	os.MkdirAll(filepath.Join(env.Home, ".ssh", "x"), 0o700)
	for p, want := range map[string]string{
		"/":                             "root directory",
		"~":                             "your home",
		filepath.Dir(env.Home):          "holds ~,",
		"~/.ssh":                        "is ~/.ssh, ssh's keys",
		"~/.ssh/x":                      "lies in ~/.ssh",
		"~/.gnupg":                      "GnuPG",
		"~/.minisign":                   "minisign",
		"~/.claude":                     "Claude's",
		"~/.config":                     "all your programs",
		"~/.config/vmchamp":             "vmchamp's own",
		"~/.cache":                      "holds ~/.cache/vmchamp",
		"~/.local/share/vmchamp/home/m": "lies in ~/.local/share/vmchamp",
	} {
		m, err := Resolve(Entry{Path: p}, env)
		if err != nil || !strings.Contains(m.Warning, want) || m.Linked {
			t.Errorf("%s: %v, warning %q, linked %v; want %q", p, err, m.Warning, m.Linked, want)
		}
	}
}

// Credential dirs (security audit MNT-5): a warning, also for what lies
// in them and what holds them.
func TestSensitiveCredentialDirs(t *testing.T) {
	env := testEnv(t)
	for p, want := range map[string]string{
		"~/.aws":                  "AWS",
		"~/.azure":                "Azure",
		"~/.kube/x":               "Kubernetes",
		"~/.docker":               "Docker",
		"~/.password-store":       "pass's",
		"~/.mozilla":              "Firefox",
		"~/.local/share/keyrings": "keyrings",
		"~/.local/share":          "holds ~/.local/share/keyrings",
		"~/.config/gh":            "GitHub",
		"~/.config/gcloud/x":      "Google Cloud",
	} {
		os.MkdirAll(Entry{Path: p}.Expand(env.Home), 0o700)
		m, err := Resolve(Entry{Path: p}, env)
		if err != nil || !strings.Contains(m.Warning, want) {
			t.Errorf("%s: %v, warning %q; want %q", p, err, m.Warning, want)
		}
	}
}

// Pin records a real path once and refuses another one later (MNT-1);
// only the mounts of its kind (global or the project's).
func TestPin(t *testing.T) {
	rec := Reals{}
	a := Mount{Entry: Entry{Path: "~/a"}, Host: "/h/a"}
	g := Mount{Entry: Entry{Path: "/g"}, Host: "/g", Global: true}
	if added, err := Pin([]Mount{a, g}, rec, false); !added || err != nil || len(rec) != 1 || rec["~/a"] != "/h/a" {
		t.Fatalf("first: %v %v %v", added, err, rec)
	}
	if added, err := Pin([]Mount{a}, rec, false); added || err != nil {
		t.Errorf("same: %v %v", added, err)
	}
	a.Host = "/h/.ssh"
	_, err := Pin([]Mount{a}, rec, false)
	var mv *Moved
	if !errors.As(err, &mv) || mv.Was != "/h/a" || !strings.Contains(err.Error(), "now leads to /h/.ssh") {
		t.Errorf("moved: %v", err)
	}
	// Saved and read back; empty removes the file.
	path := filepath.Join(t.TempDir(), "d", "m.json")
	if err := SaveReals(path, rec); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadReals(path); err != nil || got["~/a"] != "/h/a" {
		t.Errorf("load: %v %v", got, err)
	}
	if err := SaveReals(path, Reals{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("an empty record stays")
	}
	os.WriteFile(path, []byte("{"), 0o600)
	if _, err := LoadReals(path); err == nil {
		t.Error("a broken record reads")
	}
}

// Refused: only what cannot work, the project and what lies in it.
func TestResolveRefused(t *testing.T) {
	env := testEnv(t)
	for _, p := range []string{"~/src/app", "~/src/app/sub"} {
		_, err := Resolve(Entry{Path: p}, env)
		var r *Refusal
		if !errors.As(err, &r) {
			t.Errorf("%s: %v, want a refusal", p, err)
		}
	}
}

// A link to a sensitive dir warns by its real path (Linked); the
// project reached through one is refused.
func TestResolveSymlinks(t *testing.T) {
	env := testEnv(t)
	links := map[string]string{
		"notes":        env.Home,                           // the home
		"keys":         filepath.Join(env.Home, ".ssh"),    // ssh's
		"dotfiles/ssh": filepath.Join(env.Home, ".ssh"),    // through a dir that is fine
		"conf":         filepath.Join(env.Home, ".config"), // as a whole
	}
	for l, to := range links {
		if err := os.Symlink(to, filepath.Join(env.Home, l)); err != nil {
			t.Fatal(err)
		}
		m, err := Resolve(Entry{Path: "~/" + l}, env)
		if err != nil || !m.Linked || !strings.Contains(m.Warning, "a symlink leads there") {
			t.Errorf("~/%s -> %s: %v %+v, want a warning of the link", l, to, err, m)
		}
	}
	// A link to a fine dir: mounted by its real path, placed by the
	// path given.
	os.Symlink(filepath.Join(env.Home, "dotfiles"), filepath.Join(env.Home, "df"))
	m, err := Resolve(Entry{Path: "~/df"}, env)
	if err != nil || m.Host != filepath.Join(env.Home, "dotfiles") || m.Guest != HostRoot+filepath.Join(env.Home, "df") || m.Warning != "" {
		t.Errorf("~/df: %+v %v", m, err)
	}
	// The project through a link, and by its real path when reached
	// through one: refused.
	os.Symlink(filepath.Join(env.Home, "src"), filepath.Join(env.Home, "work"))
	if _, err := Resolve(Entry{Path: "~/work/app"}, env); err == nil {
		t.Error("the project through a link: not refused")
	}
	real := env.Project
	env.Project = filepath.Join(env.Home, "work", "app")
	if _, err := Resolve(Entry{Path: real}, env); err == nil {
		t.Error("the project by its real path: not refused")
	}
}

func TestResolveMissing(t *testing.T) {
	env := testEnv(t)
	if _, err := Resolve(Entry{Path: "~/nope"}, env); !errors.Is(err, ErrMissing) {
		t.Errorf("missing: %v", err)
	}
	os.WriteFile(filepath.Join(env.Home, "dotfiles", "file"), nil, 0o600)
	if _, err := Resolve(Entry{Path: "~/dotfiles/file"}, env); err == nil || !strings.Contains(err.Error(), "only directories") || !strings.Contains(err.Error(), "mounts add ~/dotfiles") {
		t.Errorf("file: %v", err)
	}
}

func TestMergeResolveAll(t *testing.T) {
	env := testEnv(t)
	global := []Entry{{Path: "~/dotfiles"}, {Path: "~/ai/skills"}}
	own := []Entry{{Path: "~/ai/skills", RW: true}}
	ms := Merge(global, own)
	if len(ms) != 2 || !ms[0].Global || ms[1].Global || !ms[1].RW {
		t.Fatalf("Merge: %+v", ms)
	}
	r, err := ResolveAll(ms, env)
	if err != nil {
		t.Fatal(err)
	}
	if k := Key(r); !strings.Contains(k, HostRoot+filepath.Join(env.Home, "ai/skills")) {
		t.Errorf("Key %q", k)
	}
	// The error names the entry.
	_, err = ResolveAll(Merge([]Entry{{Path: "~/gone"}}, nil), env)
	var e *Error
	if !errors.As(err, &e) || !e.Mount.Global || !errors.Is(err, ErrMissing) {
		t.Errorf("missing global: %v", err)
	}
}

// Nested mounts: a rw one in a read-only one is fine (outer first);
// the same mode, or read-only in rw, is refused; so is one in another
// in the machine but elsewhere on the host.
func TestResolveAllNested(t *testing.T) {
	env := testEnv(t)
	ok := func(es ...Entry) []Mount {
		t.Helper()
		r, err := ResolveAll(Merge(nil, es), env)
		if err != nil {
			t.Fatalf("%v: %v", es, err)
		}
		return r
	}
	refused := func(want string, es ...Entry) {
		t.Helper()
		_, err := ResolveAll(Merge(nil, es), env)
		var r *Refusal
		if !errors.As(err, &r) || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want a refusal with %q", es, err, want)
		}
	}
	r := ok(Entry{Path: "~/ai/skills", RW: true}, Entry{Path: "~/ai"})
	if r[0].Path != "~/ai" || r[1].Path != "~/ai/skills" {
		t.Errorf("not outer first: %+v", r)
	}
	refused("already (read-only too)", Entry{Path: "~/ai"}, Entry{Path: "~/ai/skills"})
	refused("already (rw too)", Entry{Path: "~/ai", RW: true}, Entry{Path: "~/ai/skills", RW: true})
	refused("root in the machine could write it", Entry{Path: "~/ai", RW: true}, Entry{Path: "~/ai/skills"})
	// The same dir twice, by a link: the same mode refused.
	os.Symlink(filepath.Join(env.Home, "ai"), filepath.Join(env.Home, "ai2"))
	refused("already", Entry{Path: "~/ai"}, Entry{Path: "~/ai2"})
	// In ~/ai in the machine, elsewhere on the host: refused.
	os.Symlink(filepath.Join(env.Home, "dotfiles"), filepath.Join(env.Home, "ai", "df"))
	refused("on the host elsewhere", Entry{Path: "~/ai"}, Entry{Path: "~/ai/df", RW: true})
	// On the host in ~/ai, in the machine elsewhere (a link to it): a
	// rw one is fine.
	os.Symlink(filepath.Join(env.Home, "ai", "skills"), filepath.Join(env.Home, "sk"))
	ok(Entry{Path: "~/ai"}, Entry{Path: "~/sk", RW: true})
}
