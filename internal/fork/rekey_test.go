package fork

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// dirs gives the test its own vmchamp dirs.
func dirs(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
}

// keyedPaths are every path project p's key names, by what: the
// project's methods, so a new one (that Rekey must move) shows here.
func keyedPaths(t *testing.T, p *project.Project) map[string]string {
	t.Helper()
	out := map[string]string{}
	for what, f := range map[string]func() (string, error){
		"settings": p.SettingsFile, "rules": p.RulesFile,
		"record of blocks": p.BlockedFile, "git hooks seen": p.GitSeenFile, "mounts record": p.MountsFile, "home": p.HomeDir, "nix store": p.NixDiskFile, "nix volume": p.NixVolumeFile,
		"build log": p.BuildLogFile, "bridge log": p.BridgeLogFile, "custom setup": p.CustomFile,
		"custom log": p.CustomLogFile, "custom state": p.CustomStateFile,
		"bridge lock": p.BridgeLockFile, "machine lock": p.MachineLockFile,
	} {
		path, err := f()
		if err != nil {
			t.Fatal(err)
		}
		out[what] = path
	}
	return out
}

// Every file named by the project's key goes to the new key (the
// locks stay, for the caller to remove: they are made anew), the
// settings name the new dir and keep the machine's name.
func TestRekey(t *testing.T) {
	dirs(t)
	from := project.At("/src/old/app")
	from.Name = "app"
	to := project.At("/src/new/renamed")
	to.Name = "app"
	fp := keyedPaths(t, from)
	for what, path := range fp {
		if what == "home" {
			write(t, path, map[string]string{".bashrc": "x"})
			continue
		}
		content := what
		if what == "settings" {
			content = "# vmchamp setup for /src/old/app; change it with: vmchamp setup\nbackend = \"container\"\n"
		}
		write(t, filepath.Dir(path), map[string]string{filepath.Base(path): content})
	}
	// Every path-keyed file the project package names is in the list.
	if got, want := len(keyedFiles(from)), len(fp)-2; got != want {
		t.Errorf("keyedFiles has %d, the project's keyed paths (but the locks) %d", got, want)
	}
	moved, err := Rekey(from, to, "app")
	if err != nil {
		t.Fatal(err)
	}
	if moved[0] != "settings" || len(moved) != 13 {
		t.Errorf("moved %v", moved)
	}
	tp := keyedPaths(t, to)
	for what := range fp {
		lock := strings.HasSuffix(what, "lock")
		_, ferr := os.Lstat(fp[what])
		_, terr := os.Lstat(tp[what])
		if lock != (ferr == nil) || lock != (terr != nil) {
			t.Errorf("%s: old there %v, new there %v", what, ferr == nil, terr == nil)
		}
	}
	b, _ := os.ReadFile(tp["settings"])
	if want := "# vmchamp setup for /src/new/renamed; change it with: vmchamp setup\nname = \"app\"\nbackend = \"container\"\n"; string(b) != want {
		t.Errorf("settings:\n%s\nwant\n%s", b, want)
	}
	if b, _ := os.ReadFile(filepath.Join(tp["home"], ".bashrc")); string(b) != "x" {
		t.Error("the home's file")
	}
}

// A new dir with a project of its own: refused, all of them listed,
// nothing moved.
func TestRekeyConflict(t *testing.T) {
	dirs(t)
	from, to := project.At("/src/a/app"), project.At("/src/b/app")
	fp, tp := keyedPaths(t, from), keyedPaths(t, to)
	write(t, filepath.Dir(fp["settings"]), map[string]string{filepath.Base(fp["settings"]): "x", filepath.Base(fp["rules"]): "r"})
	write(t, filepath.Dir(tp["rules"]), map[string]string{filepath.Base(tp["rules"]): "theirs"})
	os.MkdirAll(tp["home"], 0o700)
	_, err := Rekey(from, to, "app")
	var c *Conflict
	if !errors.As(err, &c) || !slices.Equal(c.Taken, []string{"rules " + tp["rules"], "home " + tp["home"]}) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(fp["rules"]); err != nil {
		t.Error("moved the rules")
	}
}

// An error on the way undoes what Rekey did: here the logs (after the
// rules and the home) cannot be renamed in a cache dir that is
// read-only.
func TestRekeyUndo(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dirs(t)
	from, to := project.At("/src/a/app"), project.At("/src/b/app")
	fp, tp := keyedPaths(t, from), keyedPaths(t, to)
	write(t, filepath.Dir(fp["settings"]), map[string]string{filepath.Base(fp["settings"]): "x", filepath.Base(fp["rules"]): "r"})
	write(t, filepath.Dir(fp["build log"]), map[string]string{filepath.Base(fp["build log"]): "log"})
	os.MkdirAll(fp["home"], 0o700)
	cache := filepath.Dir(fp["build log"])
	os.Chmod(cache, 0o500)
	defer os.Chmod(cache, 0o700)
	if _, err := Rekey(from, to, "app"); err == nil {
		t.Fatal("no error")
	}
	for _, w := range []string{"settings", "rules", "home", "build log"} {
		if _, err := os.Lstat(fp[w]); err != nil {
			t.Errorf("%s not back: %v", w, err)
		}
		if _, err := os.Lstat(tp[w]); err == nil {
			t.Errorf("%s stayed at the new key", w)
		}
	}
}

func TestMoveDir(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"a/f": "1", "b/g": "2"})
	os.Mkdir(filepath.Join(dir, "empty"), 0o755)
	if err := MoveDir(filepath.Join(dir, "a"), filepath.Join(dir, "empty")); err == nil {
		t.Error("renamed over an empty dir")
	}
	if err := MoveDir(filepath.Join(dir, "a"), filepath.Join(dir, "c")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "c/f")); string(b) != "1" {
		t.Error("not moved")
	}
}
