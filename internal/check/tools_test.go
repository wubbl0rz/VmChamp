package check

import (
	"errors"
	"github.com/wubbl0rz/VmChamp/internal/version"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestSSHItem(t *testing.T) {
	// Fine is no line: only vmchamp's version shows in the section.
	if it := sshItem(nil); it.Status != OK || it.Brief != "" {
		t.Errorf("%+v", it)
	}
	if it := sshItem(errors.New("not found")); it.Status != Fail || it.Hint == "" {
		t.Errorf("missing: %+v", it)
	}
}

func TestKeygenItem(t *testing.T) {
	missing := errors.New("not found")
	if it := keygenItem(nil, false); it.Status != OK {
		t.Errorf("%+v", it)
	}
	if it := keygenItem(missing, true); it.Status != Warn {
		t.Errorf("with key: %+v", it)
	}
	if it := keygenItem(missing, false); it.Status != Fail {
		t.Errorf("without key: %+v", it)
	}
}

func TestKeyItem(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	check := func(name string, status Status, hint string) {
		t.Helper()
		it := keyItem(statKey(key))
		if it.Status != status || !strings.Contains(it.Hint, hint) {
			t.Errorf("%s: %+v", name, it)
		}
	}
	check("none", Info, "")
	os.WriteFile(key, []byte("k"), 0o600)
	check("no pub", Fail, "ssh-keygen -y -f "+key)
	os.WriteFile(key+".pub", []byte("p"), 0o644)
	check("ok", OK, "")
	os.Chmod(key, 0o644)
	check("too open", Warn, "chmod 600 "+key)
}

func TestBuildItem(t *testing.T) {
	bi := &debug.BuildInfo{GoVersion: "go1.26.0"}
	if it := buildItem(bi); it.Status != Info || it.Brief != version.String() || it.Detail != "go1.26.0" {
		t.Errorf("%+v", it)
	}
	if it := buildItem(nil); it.Status != Info || it.Brief != version.String() {
		t.Errorf("%+v", it)
	}
}

// The root key is checked as the ssh key is, in vmchamp's keys dir.
func TestToolsRootKey(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	find := func() *Item {
		for _, it := range Tools(&Env{Home: t.TempDir()}).Items {
			if it.Label == "root key" {
				return &it
			}
		}
		return nil
	}
	if it := find(); it == nil || it.Status != Info {
		t.Errorf("no root key yet: %+v", it)
	}
	dir := filepath.Join(data, "vmchamp", "keys")
	os.MkdirAll(dir, 0o700)
	key := filepath.Join(dir, "root_ed25519")
	os.WriteFile(key, []byte("k"), 0o644)
	os.WriteFile(key+".pub", []byte("p"), 0o644)
	if it := find(); it == nil || it.Status != Warn || it.Hint != "chmod 600 "+key {
		t.Errorf("root key too open: %+v", it)
	}
}

// Tools creates nothing in the home it looks at.
func TestToolsReadOnly(t *testing.T) {
	home := t.TempDir()
	s := Tools(&Env{Home: home})
	if s.Title != "version" || len(s.Items) < 4 {
		t.Fatalf("%+v", s)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("Tools created %v", entries)
	}
	if it := Tools(&Env{}); len(it.Items) == 0 {
		t.Error("no items without a home")
	}
}
