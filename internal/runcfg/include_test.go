package runcfg

import (
	"os"
	"path/filepath"
	"testing"
)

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
		if got := IncludeOf(c.config, IncludeLine); got != c.want {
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
