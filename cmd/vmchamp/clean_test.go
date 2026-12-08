package main

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// removeSettings: a project, a scratch machine too, loses its settings
// and network rules.
func TestRemoveSettings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	for _, p := range []*project.Project{{Name: "app", Dir: "/p/app"}, {Name: "tmp"}} {
		conf, _ := p.SettingsFile()
		os.MkdirAll(filepath.Dir(conf), 0o755)
		os.WriteFile(conf, []byte("cpus = 1\n"), 0o644)
		rules, _ := p.RulesFile()
		os.WriteFile(rules, []byte("allow github.com\n"), 0o600)
		if gone, err := removeSettings(p); err != nil || !gone {
			t.Errorf("%s: %v, %v", p.Name, gone, err)
		}
		if exists(conf) || exists(rules) {
			t.Errorf("%s: settings there %v, rules there %v", p.Name, exists(conf), exists(rules))
		}
		// Nothing left: no error, nothing removed.
		if gone, err := removeSettings(p); err != nil || gone {
			t.Errorf("%s again: %v, %v", p.Name, gone, err)
		}
	}
}

// removeCacheFiles leaves nothing of the project in the cache dir, which
// would be a gone project's leftovers.
func TestRemoveCacheFiles(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	p := project.Scratch("tmp")
	var paths []string
	for _, f := range []func() (string, error){p.BridgeLockFile, p.BridgeLogFile, p.BuildLogFile} {
		path, _ := f()
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("x"), 0o644)
		paths = append(paths, path)
	}
	removeCacheFiles(ui.NewTask("tmp", time.Now()), p)
	if left, _ := os.ReadDir(filepath.Dir(paths[0])); len(left) > 0 {
		t.Errorf("left in the cache dir: %v", left)
	}
	removeCacheFiles(ui.NewTask("tmp", time.Now()), p) // nothing there: fine
}

// removeLeftovers removes a project that is gone for sure without
// asking; one that may only look gone (a drive not mounted) only when
// the user says so, or --yes. Without a terminal and --yes it removes
// nothing: an error names --yes.
func TestRemoveLeftoversUnsure(t *testing.T) {
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	for _, tc := range []struct {
		yes, interactive bool
		answer           string
		keep             bool
	}{{false, false, "", true}, {false, true, "n\n", true}, {false, true, "y\n", false}, {true, false, "", false}} {
		d := t.TempDir()
		sureHome, unsureHome := filepath.Join(d, "a-1", "home"), filepath.Join(d, "b-2", "home")
		for _, h := range []string{sureHome, unsureHome} {
			os.MkdirAll(h, 0o755)
			os.WriteFile(filepath.Join(h, "work.txt"), []byte("x"), 0o644)
		}
		ls := []check.Leftover{
			{Item: check.Item{Label: "a", Detail: "project gone"}, Kind: "gone project", Paths: []string{sureHome}},
			{Item: check.Item{Label: "b", Detail: "project not found"}, Kind: "gone project", Paths: []string{unsureHome},
				Unsure: "/mnt/usb is empty, a mount point without its drive?"},
		}
		var out strings.Builder
		err := removeLeftovers(context.Background(), ls, tc.yes, tc.interactive, bufio.NewReader(strings.NewReader(tc.answer)), &out)
		if !tc.yes && !tc.interactive {
			if err == nil || !strings.Contains(err.Error(), "b (/mnt/usb is empty, a mount point without its drive?)") || !strings.Contains(err.Error(), "pass --yes") {
				t.Errorf("no terminal: %v", err)
			}
			if !exists(sureHome) || !exists(unsureHome) {
				t.Errorf("no terminal: removed some (sure there %v, unsure there %v)", exists(sureHome), exists(unsureHome))
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if exists(sureHome) {
			t.Errorf("%+v: the home of a gone project is there", tc)
		}
		if exists(unsureHome) != tc.keep {
			t.Errorf("%+v: unsure home there %v\n%s", tc, exists(unsureHome), out.String())
		}
	}
}
