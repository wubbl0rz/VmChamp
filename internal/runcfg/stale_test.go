package runcfg

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// staleHome is a home with the default setup, setups a (its config dir
// gone, two entries), b (there), c (only its Include line, its subdir
// gone), d (a subdir without a mark), e (a mark of another hash), l (a
// link), and the current setup cur (config dir gone too), and the
// user's own lines around them in ~/.ssh/config.
type staleHome struct {
	home, root            string
	a, b, c, d, e, l, cur Setup
	mine                  string // the user's lines
}

func newStaleHome(t *testing.T) staleHome {
	t.Helper()
	h := staleHome{home: t.TempDir(), root: t.TempDir()}
	cfg := func(n string) string { return filepath.Join(h.root, n, "config") }
	h.a, h.b, h.c = SetupOf(h.home, cfg("a")), SetupOf(h.home, cfg("b")), SetupOf(h.home, cfg("c"))
	h.d, h.e, h.l = SetupOf(h.home, cfg("d")), SetupOf(h.home, cfg("e")), SetupOf(h.home, cfg("l"))
	h.cur = SetupOf(h.home, cfg("cur"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Marks name the setups' own config dirs; e's names b's.
	for s, n := range map[Setup]string{h.a: "a", h.b: "b", h.cur: "cur"} {
		must(s.MkDir(cfg(n)))
	}
	must(os.MkdirAll(h.e.Dir, 0o700))
	must(os.WriteFile(filepath.Join(h.e.Dir, setupMark), []byte(cfg("b")+"\n"), 0o600))
	must(os.MkdirAll(h.d.Dir, 0o700))
	must(os.MkdirAll(filepath.Join(h.root, "elsewhere"), 0o700))
	must(os.WriteFile(filepath.Join(h.root, "elsewhere", setupMark), []byte(cfg("l")+"\n"), 0o600))
	must(os.Symlink(filepath.Join(h.root, "elsewhere"), h.l.Dir))
	must(os.MkdirAll(cfg("b"), 0o700))
	for _, n := range []string{"x", "y"} {
		must(os.WriteFile(filepath.Join(h.a.Dir, n+".conf"), []byte("Host x\n"), 0o600))
	}
	must(os.WriteFile(filepath.Join(h.a.Dir, "x.known_hosts"), []byte("k\n"), 0o600))

	h.mine = "# my hosts\nInclude ~/.ssh/vmchamp/setup-0123456789ab/own.conf\nHost x\n  User y\n"
	must(os.MkdirAll(filepath.Join(h.home, ".ssh"), 0o700))
	must(os.WriteFile(sshConfigPath(h.home), []byte(h.mine), 0o600))
	for _, s := range []Setup{h.a, h.b, h.c, h.d, h.e, h.l, h.cur, {Include: IncludeLine}} {
		if _, err := EnsureInclude(h.home, s.Include); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// gone is SetupGone without the look at mounts.
func gone(dir string) bool {
	_, err := os.Stat(dir)
	return os.IsNotExist(err)
}

// Only a setup whose config dir its mark names is gone, or an Include
// line whose subdir is gone, is stale: never the current setup, the
// default one, a subdir without a mark or with another setup's, a link,
// or the user's own Include.
func TestStaleSetups(t *testing.T) {
	h := newStaleHome(t)
	got := StaleSetups(h.home, h.cur, gone)
	var dirs []string
	for _, s := range got {
		dirs = append(dirs, s.Dir)
	}
	want := []string{h.a.Dir, h.c.Dir}
	slices.Sort(want)
	if !slices.Equal(dirs, want) {
		t.Fatalf("stale %q, want %q", dirs, want)
	}
	for _, s := range got {
		switch s.Dir {
		case h.a.Dir:
			if s.ConfigDir != filepath.Join(h.root, "a", "config") || !s.Included || !slices.Equal(s.Entries, []string{"x", "y"}) || s.Include != h.a.Include {
				t.Errorf("a: %+v", s)
			}
		case h.c.Dir:
			if s.ConfigDir != "" || !s.Included || s.Include != h.c.Include {
				t.Errorf("c: %+v", s)
			}
		}
	}
	// Another setup sees the current one as stale.
	if s := StaleSetups(h.home, h.b, gone); len(s) != 3 {
		t.Errorf("from b: %d stale, want a, c and cur", len(s))
	}
	// Nothing is stale while every config dir is there.
	if s := StaleSetups(h.home, h.cur, func(string) bool { return false }); len(s) != 1 || s[0].Dir != h.c.Dir {
		t.Errorf("nothing gone: %+v", s)
	}
}

// Removing a stale setup takes its Include line, the comment above it,
// and its subdir; ~/.ssh/config keeps every other line as it was, its
// mode, and stays a link if it is one.
func TestRemoveStaleSetup(t *testing.T) {
	for _, link := range []bool{false, true} {
		h := newStaleHome(t)
		cfg := sshConfigPath(h.home)
		if link {
			real := filepath.Join(h.root, "dotfiles-ssh-config")
			b, _ := os.ReadFile(cfg)
			os.WriteFile(real, b, 0o640)
			os.Remove(cfg)
			if err := os.Symlink(real, cfg); err != nil {
				t.Fatal(err)
			}
		}
		// What is left: the config without the two blocks, built the
		// way EnsureInclude adds them.
		want := h.mine
		for _, s := range []Setup{h.b, h.d, h.e, h.l, h.cur, {Include: IncludeLine}} {
			want = withInclude(want, s.Include)
		}
		for _, s := range StaleSetups(h.home, h.cur, gone) {
			if ok, err := RemoveStaleSetup(h.home, s, gone); err != nil || !ok {
				t.Fatalf("remove %s: %v %v", s.Dir, ok, err)
			}
		}
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("link %v: config\n%s\nwant\n%s", link, b, want)
		}
		if _, err := os.Stat(h.a.Dir); !os.IsNotExist(err) {
			t.Errorf("a's subdir is still there: %v", err)
		}
		for _, d := range []string{h.b.Dir, h.d.Dir, h.e.Dir, h.cur.Dir, filepath.Join(h.root, "elsewhere", setupMark), filepath.Join(SSHDir(h.home), "..", "config")} {
			if _, err := os.Stat(d); err != nil {
				t.Errorf("gone: %v", err)
			}
		}
		fi, _ := os.Lstat(cfg)
		switch {
		case link && fi.Mode()&os.ModeSymlink == 0:
			t.Error("the link to the config is gone")
		case link:
			if st, _ := os.Stat(cfg); st.Mode().Perm() != 0o640 {
				t.Errorf("link target mode %v", st.Mode().Perm())
			}
		case fi.Mode().Perm() != 0o600:
			t.Errorf("config mode %v", fi.Mode().Perm())
		}
		if s := StaleSetups(h.home, h.cur, gone); len(s) != 0 {
			t.Errorf("still stale: %+v", s)
		}
	}
}

// A setup that comes back between the look and the removal keeps its
// Include line and its entries.
func TestRemoveStaleSetupCameBack(t *testing.T) {
	h := newStaleHome(t)
	before, _ := os.ReadFile(sshConfigPath(h.home))
	for _, s := range StaleSetups(h.home, h.cur, gone) {
		if s.Dir == h.a.Dir {
			os.MkdirAll(s.ConfigDir, 0o700)
		} else {
			os.MkdirAll(s.Dir, 0o700) // c starts again: its subdir first
		}
		if ok, err := RemoveStaleSetup(h.home, s, gone); err != nil || ok {
			t.Errorf("%s came back, removed: %v %v", s.Dir, ok, err)
		}
	}
	if after, _ := os.ReadFile(sshConfigPath(h.home)); string(after) != string(before) {
		t.Errorf("config changed:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(h.a.Dir, "x.conf")); err != nil {
		t.Errorf("a's entry: %v", err)
	}
}

// A config with nothing but a stale setup's lines was vmchamp's: it goes.
func TestRemoveStaleSetupLastLine(t *testing.T) {
	home := t.TempDir()
	s := SetupOf(home, "/nonexistent/vmchamp-stale-test/config")
	if _, err := EnsureInclude(home, s.Include); err != nil {
		t.Fatal(err)
	}
	st := StaleSetups(home, Setup{}, gone)
	if len(st) != 1 {
		t.Fatalf("stale %+v", st)
	}
	if ok, err := RemoveStaleSetup(home, st[0], gone); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if _, err := os.Stat(sshConfigPath(home)); !os.IsNotExist(err) {
		t.Errorf("config still there: %v", err)
	}
}
