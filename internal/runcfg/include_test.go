package runcfg

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Many setups add their Include lines at once (first starts side by
// side): none is lost (audit2 SSH-5: read-modify-write without a lock).
func TestEnsureIncludeConcurrent(t *testing.T) {
	home := t.TempDir()
	var lines []string
	for i := range 16 {
		lines = append(lines, SetupOf(home, filepath.Join(home, "cfg", strconv.Itoa(i))).Include)
	}
	var wg sync.WaitGroup
	for _, l := range lines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := EnsureInclude(home, l); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	b, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if !HasInclude("", string(b), l) {
			t.Errorf("lost %q:\n%s", l, b)
		}
	}
}

// A change by someone else (the user's editor) between vmchamp's read
// and its rename is not overwritten: writeSSHConfigIf refuses, and
// updateSSHConfig starts again from the new content.
func TestUpdateSSHConfigRereads(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".ssh", "config")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("Host a\n"), 0o600)
	n := 0
	err := updateSSHConfig(home, true, func(config string, _ bool) (string, error) {
		n++
		if n == 1 {
			os.WriteFile(path, []byte("Host a\nHost b\n"), 0o600) // the editor saves
		}
		return withInclude(config, IncludeLine), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if n != 2 || !strings.Contains(string(b), "Host b\n") || !HasInclude("", string(b), IncludeLine) {
		t.Errorf("%d rounds:\n%s", n, b)
	}
}

func TestIncludeOf(t *testing.T) {
	for _, c := range []struct {
		config string
		want   IncludeState
	}{
		{"", IncludeMissing},
		{"Host x\n  User y\n", IncludeMissing},
		{IncludeLine + "\nHost x\n", IncludeTop},
		{"# mine\nInclude ~/.ssh/other/*\n" + IncludeLine + "\n", IncludeTop},
		{"Host x\n  User y\n" + IncludeLine + "\n", IncludeLate},
		{"Match all\n" + IncludeLine + "\n", IncludeLate},
		{"  include ~/.ssh/vmchamp/*.conf\nHost x\n", IncludeTop},
	} {
		if got := IncludeOf("", c.config, IncludeLine); got != c.want {
			t.Errorf("%q: %v, want %v", c.config, got, c.want)
		}
	}
}

// FixInclude adds a missing Include, moves a late one to the top, keeps
// one at the top; RemoveInclude takes vmchamp's lines out and leaves the
// rest byte for byte, also through a symlink.
func TestFixRemoveInclude(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".ssh", "config")
	read := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// No file: added, then removed to an empty file.
	if s, err := FixInclude(home, IncludeLine); err != nil || s != IncludeMissing {
		t.Fatalf("no file: %v %v", s, err)
	}
	if got := read(); got != includeComment+"\n"+IncludeLine+"\n" {
		t.Fatalf("added: %q", got)
	}
	if s, err := FixInclude(home, IncludeLine); err != nil || s != IncludeTop {
		t.Fatalf("again: %v %v", s, err)
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || !ok {
		t.Fatalf("removed: %v %v", ok, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the config vmchamp made is still there, empty")
	}

	// The user's config, the Include late: moved up.
	mine := "# my hosts\nHost a\n  User b\n\nHost *\n  ServerAliveInterval 30\n"
	os.Remove(path)
	os.WriteFile(path, []byte(mine+IncludeLine+"\n"), 0o640)
	if s, err := FixInclude(home, IncludeLine); err != nil || s != IncludeLate {
		t.Fatalf("late: %v %v", s, err)
	}
	want := includeComment + "\n" + IncludeLine + "\n\n" + mine
	if got := read(); got != want {
		t.Fatalf("moved:\n%q\nwant\n%q", got, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || !ok || read() != mine {
		t.Fatalf("removed: %v %v %q", ok, err, read())
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || ok || read() != mine {
		t.Fatalf("nothing to remove: %v %v %q", ok, err, read())
	}

	// A symlinked config stays a link.
	target := filepath.Join(home, "dotfiles-ssh-config")
	os.WriteFile(target, []byte(mine), 0o600)
	os.Remove(path)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := FixInclude(home, IncludeLine); err != nil {
		t.Fatal(err)
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || !ok {
		t.Fatalf("link: %v %v", ok, err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("not a link any more: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != mine {
		t.Errorf("target: %q", b)
	}

	// No file: nothing.
	other := t.TempDir()
	if ok, err := RemoveInclude(other, IncludeLine); ok || err != nil {
		t.Errorf("no file: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(other, ".ssh")); err == nil {
		t.Error("RemoveInclude made ~/.ssh")
	}
}

// The user's own Include of a dir named vmchamp (inside Host prod) is
// none of vmchamp's: self repair and uninstall keep it byte for byte
// and leave it where it is (audit2 SSH-2: any line with "vmchamp/" in
// it counted as the default setup's and was deleted).
func TestIncludeUsersVmchampDirKept(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".ssh", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := "Host prod\n  Include ~/dotfiles/vmchamp/prod-only.conf\n  User me\n"
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := FixInclude(home, IncludeLine); err != nil || s != IncludeMissing {
		t.Fatalf("fix: %v %v", s, err)
	}
	b, _ := os.ReadFile(path)
	if want := includeComment + "\n" + IncludeLine + "\n\n" + mine; string(b) != want {
		t.Fatalf("after repair:\n%s\nwant:\n%s", b, want)
	}
	if ok, err := RemoveInclude(home, IncludeLine); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if b, _ := os.ReadFile(path); string(b) != mine {
		t.Fatalf("after uninstall:\n%q\nwant\n%q", b, mine)
	}
	for line, want := range map[string]bool{
		"Include ~/.ssh/vmchamp/*.conf":                    true,
		"include \"~/.ssh/vmchamp/*.conf\"":                true,
		"Include vmchamp/*.conf":                           true,
		"Include " + home + "/.ssh/vmchamp/*.conf":         true,
		"Include ~/.ssh/vmchamp/setup-0123456789ab/*.conf": true,
		"Include ~/dotfiles/vmchamp/x.conf":                false,
		"Include ~/.ssh/vmchamp/*.conf ~/.ssh/other":       false,
		"Include ~/.ssh/vmchamp/evil/*.conf":               false,
		"Include ~/.ssh/vmchamp/setup-0123456789ab/x.conf": false,
		"Include /etc/vmchamp/*.conf":                      false,
		// The same path below another home is not this home's.
		"Include /mnt/backup/olduser/.ssh/vmchamp/*.conf":                    false,
		"Include /mnt/backup/olduser/.ssh/vmchamp/setup-0123456789ab/*.conf": false,
		"Include " + home + "x/.ssh/vmchamp/*.conf":                          false,
		"Include " + home + "/.ssh/vmchamp/setup-0123456789ab/*.conf":        true,
	} {
		if _, ok := includeSetup(home, line); ok != want {
			t.Errorf("%q: vmchamp's %v, want %v", line, ok, want)
		}
	}
}
