package testguard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type runner func() int

func (r runner) Run() int { return r() }

// The guard sees a new file and one written again with the same content,
// not what running machines write, and fails the run on them.
func TestGuard(t *testing.T) {
	conf, data, cache := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(p, s string) string {
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write(filepath.Join(cache, "vmchamp-virtiofsd.apparmor"), "profile\n")
	past := time.Now().Add(-time.Hour)
	os.Chtimes(old, past, past)
	write(filepath.Join(conf, "config.toml"), "a\n")
	g := New([]Dir{{Path: conf}, {Path: data}, {Path: cache, Skip: []string{"vm/machines"}}})
	if paths := g.Wrote(); len(paths) != 0 {
		t.Fatalf("nothing written: %q", paths)
	}

	write(old, "profile\n")
	rules := write(filepath.Join(conf, "projects", "auth-e3b0c442.rules"), "allow name/https @codex:@https\n")
	key := write(filepath.Join(data, "keys", "root_ed25519"), "k\n")
	loginRules := write(filepath.Join(data, "auth", "machine", "vmchamp-auth-e3b0c442.rules"), "x\n")
	// A running machine's or bridge's.
	write(filepath.Join(conf, "projects", "api-1234.blocked"), "x\n")
	write(filepath.Join(cache, "projects", "web-1234.bridge.log"), "x\n")
	write(filepath.Join(cache, "projects", "web-1234.machine.lock"), "")
	write(filepath.Join(cache, "vm", "machines", "vmchamp-web", "root.qcow2"), "x\n")
	write(filepath.Join(data, "home", "web-1234", ".bash_history"), "ls\n")
	write(filepath.Join(data, "auth", "machine", "home", ".bashrc"), "x\n")

	want := []string{loginRules, key, rules, old}
	slices.Sort(want)
	if paths := g.Wrote(); !slices.Equal(paths, want) {
		t.Errorf("wrote: %q, want %q", paths, want)
	}
	var msg strings.Builder
	if code := g.Run(runner(func() int { return 0 }), &msg); code != 1 || !strings.Contains(msg.String(), old) || !strings.Contains(msg.String(), "VMCHAMP_DIR") {
		t.Errorf("run: %d %q", code, msg.String())
	}

	// Nothing written: the tests' own code.
	g = New(g.Dirs)
	msg.Reset()
	if code := g.Run(runner(func() int { return 3 }), &msg); code != 3 || msg.Len() != 0 {
		t.Errorf("clean run: %d %q", code, msg.String())
	}
}

// The user's dirs are the run's config, data and cache dirs.
func TestUserDirs(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", "/v")
	var got []string
	for _, d := range UserDirs() {
		got = append(got, d.Path)
	}
	if want := []string{"/v/config", "/v/data", "/v/cache"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
