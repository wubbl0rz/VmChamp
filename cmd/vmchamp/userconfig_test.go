package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// userConfigGuard holds the tests out of the config dir they were started
// with (the user's ~/.config/vmchamp unless the run has its own): a test
// that needs a config dir takes one of its own (isolatedProject, authTest).
// It notes what is there before the tests and fails the run when a file is
// new or changed after them. Not looked at: what a running machine's
// bridge writes there meanwhile (.blocked, .lock). The same for the login
// machine's settings and rules in the data dir (auth/machine, its files
// only: not the home beside them, which a running login machine writes).
type userConfigGuard struct {
	dir  string
	seen map[string]string

	loginDir  string
	loginSeen map[string]string
}

func newUserConfigGuard() userConfigGuard {
	var g userConfigGuard
	if dir, err := project.ConfigDir(); err == nil {
		g.dir, g.seen = dir, userConfigFiles(dir)
	}
	if dir, err := project.DataDir(); err == nil {
		g.loginDir = filepath.Join(dir, "auth", "machine")
		g.loginSeen = topFiles(g.loginDir)
	}
	return g
}

// topFiles is userConfigFiles of dir's own files, not of its subdirs.
func topFiles(dir string) map[string]string {
	files := map[string]string{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && !strings.HasSuffix(e.Name(), ".blocked") && !strings.HasSuffix(e.Name(), ".lock") {
			files[filepath.Join(dir, e.Name())] = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return files
}

func userConfigFiles(dir string) map[string]string {
	files := map[string]string{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".blocked") || strings.HasSuffix(path, ".lock") {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			files[path] = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
		}
		return nil
	})
	return files
}

// wrote lists the files that are new or changed since the guard was made.
func (g userConfigGuard) wrote() []string {
	var paths []string
	if g.dir != "" {
		for path, now := range userConfigFiles(g.dir) {
			if g.seen[path] != now {
				paths = append(paths, path)
			}
		}
	}
	if g.loginDir != "" {
		for path, now := range topFiles(g.loginDir) {
			if g.loginSeen[path] != now {
				paths = append(paths, path)
			}
		}
	}
	slices.Sort(paths)
	return paths
}

// run runs the tests and fails the run when one of them wrote into the
// config dir.
func (g userConfigGuard) run(m *testing.M) int {
	code := m.Run()
	if paths := g.wrote(); len(paths) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: a test wrote into the config or data dir the run was started with (%s, %s), not into one of its own:\n  %s\n", g.dir, g.loginDir, strings.Join(paths, "\n  "))
		fmt.Fprintln(os.Stderr, "give that test its own dirs (isolatedProject, authTest); the files are left as they are")
		return 1
	}
	return code
}

// The guard sees a new and a changed file, and not a bridge's.
func TestUserConfigGuard(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "config.toml")
	os.WriteFile(old, []byte("a\n"), 0o600)
	g := userConfigGuard{dir: dir, seen: userConfigFiles(dir)}
	if paths := g.wrote(); len(paths) != 0 {
		t.Fatalf("nothing written: %q", paths)
	}
	os.MkdirAll(filepath.Join(dir, "projects"), 0o700)
	rules := filepath.Join(dir, "projects", "auth-e3b0c442.rules")
	os.WriteFile(rules, []byte("allow name/https @codex:@https\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "projects", "api-1234.blocked"), []byte("x\n"), 0o600)
	os.WriteFile(old, []byte("a\nb\n"), 0o600)
	if paths := g.wrote(); !slices.Equal(paths, []string{old, rules}) {
		t.Errorf("wrote: %q, want %q", paths, []string{old, rules})
	}

	// The login machine's files in the data dir; not its home.
	login := filepath.Join(t.TempDir(), "auth", "machine")
	os.MkdirAll(filepath.Join(login, "home"), 0o700)
	g = userConfigGuard{loginDir: login, loginSeen: topFiles(login)}
	os.WriteFile(filepath.Join(login, "home", ".bashrc"), []byte("x\n"), 0o600)
	loginRules := filepath.Join(login, "vmchamp-auth-e3b0c442.rules")
	os.WriteFile(loginRules, []byte("allow name/https @claude-code:@https\n"), 0o600)
	if paths := g.wrote(); !slices.Equal(paths, []string{loginRules}) {
		t.Errorf("wrote in the data dir: %q, want %q", paths, []string{loginRules})
	}
}
