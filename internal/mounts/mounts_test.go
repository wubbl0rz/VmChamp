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
		Home: home, VMHome: "/home/m", Project: filepath.Join(home, "src", "app"),
		Own: []string{filepath.Join(home, ".config/vmchamp"), filepath.Join(home, ".cache/vmchamp"), filepath.Join(home, ".local/share/vmchamp")},
	}
}

func TestResolveTargets(t *testing.T) {
	env := testEnv(t)
	m, err := Resolve(Entry{Path: "~/ai/skills", RW: true}, env)
	if err != nil {
		t.Fatal(err)
	}
	if m.Guest != "/home/m/ai/skills" || m.Host != filepath.Join(env.Home, "ai/skills") {
		t.Errorf("~/ai/skills: %+v", m)
	}
	if m.Volume() != m.Host+":/home/m/ai/skills" {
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
	// Allowed: a dir in ~/.claude and ~/.config.
	for _, p := range []string{"~/.claude/skills", "~/.config/nvim"} {
		if _, err := Resolve(Entry{Path: p}, env); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestResolveRefused(t *testing.T) {
	env := testEnv(t)
	for _, p := range []string{
		"/", "~", filepath.Dir(env.Home), // root, home, above it
		"~/.ssh", "~/.gnupg", "~/.minisign", // keys
		"~/.claude", "~/.config", // as a whole
		"~/.config/vmchamp", "~/.cache", "~/.cache/vmchamp", "~/.local/share/vmchamp/home/m", // vmchamp's
		"~/src", "~/src/app", "~/src/app/sub", // the project, above it, in it
	} {
		_, err := Resolve(Entry{Path: p}, env)
		var r *Refusal
		if !errors.As(err, &r) {
			t.Errorf("%s: %v, want a refusal", p, err)
		}
	}
	// In ~/.ssh: a dir there too.
	os.MkdirAll(filepath.Join(env.Home, ".ssh", "x"), 0o700)
	if _, err := Resolve(Entry{Path: "~/.ssh/x"}, env); err == nil {
		t.Error("~/.ssh/x: not refused")
	}
}

// A link to a refused dir is refused by its real path; one the env's
// dirs are reached through too.
func TestResolveSymlinks(t *testing.T) {
	env := testEnv(t)
	links := map[string]string{
		"notes":        env.Home,                           // the home
		"keys":         filepath.Join(env.Home, ".ssh"),    // ssh's
		"dotfiles/ssh": filepath.Join(env.Home, ".ssh"),    // through a dir that is fine
		"work":         filepath.Join(env.Home, "src"),     // holds the project
		"conf":         filepath.Join(env.Home, ".config"), // as a whole
	}
	for l, to := range links {
		if err := os.Symlink(to, filepath.Join(env.Home, l)); err != nil {
			t.Fatal(err)
		}
		_, err := Resolve(Entry{Path: "~/" + l}, env)
		var r *Refusal
		if !errors.As(err, &r) {
			t.Errorf("~/%s -> %s: %v, want a refusal", l, to, err)
		}
	}
	// A link to a fine dir: mounted by its real path, placed by the
	// path given.
	os.Symlink(filepath.Join(env.Home, "dotfiles"), filepath.Join(env.Home, "df"))
	m, err := Resolve(Entry{Path: "~/df"}, env)
	if err != nil || m.Host != filepath.Join(env.Home, "dotfiles") || m.Guest != "/home/m/df" {
		t.Errorf("~/df: %+v %v", m, err)
	}
	// The project reached through a link: its real path is refused too.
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
	os.WriteFile(filepath.Join(env.Home, "file"), nil, 0o600)
	if _, err := Resolve(Entry{Path: "~/file"}, env); err == nil || !strings.Contains(err.Error(), "not a directory") {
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
	if k := Key(r); !strings.Contains(k, "/home/m/ai/skills,") && !strings.HasSuffix(k, "/home/m/ai/skills") {
		t.Errorf("Key %q", k)
	}
	// Nested: refused.
	if _, err := ResolveAll(Merge(nil, []Entry{{Path: "~/ai"}, {Path: "~/ai/skills"}}), env); err == nil || !strings.Contains(err.Error(), "mount only one") {
		t.Errorf("nested: %v", err)
	}
	// The error names the entry.
	_, err = ResolveAll(Merge([]Entry{{Path: "~/gone"}}, nil), env)
	var e *Error
	if !errors.As(err, &e) || !e.Mount.Global || !errors.Is(err, ErrMissing) {
		t.Errorf("missing global: %v", err)
	}
}
