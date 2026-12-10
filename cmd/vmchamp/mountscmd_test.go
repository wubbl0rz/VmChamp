package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

func TestEntryPath(t *testing.T) {
	for in, want := range map[string]string{
		"/h/u/dotfiles":     "~/dotfiles",
		"/h/u/ai/skills:rw": "~/ai/skills:rw",
		"/h/u":              "~",
		"/h/u/":             "~",
		"/srv/data/":        "/srv/data",
		"~/x":               "~/x",
		"/h/user2/x":        "/h/user2/x",
	} {
		if got := entryPath(in, "/h/u"); got != want {
			t.Errorf("entryPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLabelMounts(t *testing.T) {
	got := labelMounts("/h/u/df:/home/m/df:ro,/srv/x:/vmchamp/host/srv/x")
	want := []plan.InfoMount{{Guest: "/home/m/df", ReadOnly: true}, {Guest: "/vmchamp/host/srv/x"}}
	if !slices.Equal(got, want) {
		t.Errorf("labelMounts = %+v", got)
	}
	if len(labelMounts("")) != 0 {
		t.Error("no label: mounts")
	}
}

// Other mounts: a vm takes them as a resize (no new machine), a
// container is replaced; a machine without the label and without
// mounts is the same.
func TestReplaceReasonsMounts(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, backend := range []string{engine.BackendVM, engine.BackendContainer} {
		s := &settings.Settings{Backend: backend, CPUs: 4, MemMiB: 8192, DiskGiB: settings.DefaultDiskGiB, Network: engine.NetInternet}
		if backend != engine.BackendVM {
			s.CPUs, s.MemMiB, s.DiskGiB = 0, 0, 0
		}
		l := map[string]string{plan.HashLabel: "h", engine.ContainerRevLabel: engine.ContainerRev}
		for k, v := range s.VM() {
			l[engine.SettingLabel(k)] = v
		}
		m := &engine.Machine{Backend: backend, Labels: l}
		s.MountsKey, s.MountsResolved = "", true
		if why, rs := replaceReasons(m, s, "", "h", ""); len(why) > 0 || rs.any() {
			t.Errorf("%s, no mounts, no label: %v %v", backend, why, rs)
		}
		s.MountsKey = "/h/df:/home/m/df:ro,/x:/vmchamp/host/x"
		why, rs := replaceReasons(m, s, "", "h", "")
		if backend == engine.BackendVM {
			if len(why) > 0 || rs.Mounts == nil || !slices.Equal(*rs.Mounts, []string{"/h/df:/home/m/df:ro", "/x:/vmchamp/host/x"}) ||
				rs.labels()[engine.SettingLabel("mounts")] != s.MountsKey {
				t.Errorf("vm: %v %+v", why, rs)
			}
			if r := rs.without("mounts"); r.any() || r.Mounts != nil {
				t.Errorf("vm without mounts: %+v", r)
			}
		} else if len(why) != 1 || !strings.Contains(why[0], "mounts changed") || rs.any() {
			t.Errorf("container: %v %+v", why, rs)
		}
		// Unresolved (setup, status without it): not compared.
		s.MountsResolved = false
		if why, rs := replaceReasons(m, s, "", "h", ""); len(why) > 0 || rs.any() {
			t.Errorf("%s unresolved: %v %v", backend, why, rs)
		}
	}
}

// mountDirCands: dirs only, each with a /, ~ kept as typed, hidden ones
// only after a dot, none with a character an entry may not have.
func TestMountDirCands(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"dotfiles", "docs", ".hidden", "a b", "ai/skills"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(home, "dfile"), nil, 0o644)
	for _, c := range []struct {
		item string
		want []string
	}{
		{"", []string{"/", "~/"}},
		{"~", []string{"~/"}},
		{"~/d", []string{"~/docs/", "~/dotfiles/"}},
		{"~/.", []string{"~/.hidden/"}},
		{"~/ai/", []string{"~/ai/skills/"}},
		{home + "/do", []string{home + "/docs/", home + "/dotfiles/"}},
		{"rel", nil},
	} {
		got := mountDirCands(c.item, home)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("mountDirCands(%q) = %q, want %q", c.item, got, c.want)
		}
	}
}

// kvCands for mounts=: the current value first, then the dirs of the
// item after the last comma.
func TestKVCandsMounts(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "dotfiles"), 0o755)
	os.MkdirAll(filepath.Join(home, "ai"), 0o755)
	t.Setenv("HOME", home)
	keys := []kvKey{{name: "mounts", list: true, dirs: true, current: func() string { return "~/x" }}}
	words := func(cur string) []string {
		var ws []string
		for _, c := range kvCands(cur, nil, keys) {
			ws = append(ws, c.word)
		}
		return ws
	}
	if got := words("mounts=~/dotfiles/,~/a"); !slices.Equal(got, []string{"mounts=~/dotfiles/,~/ai/"}) {
		t.Errorf("mounts=~/dotfiles/,~/a: %q", got)
	}
	if got := words("mounts="); !slices.Equal(got, []string{"mounts=~/x", "mounts=~/", "mounts=/"}) {
		t.Errorf("mounts=: %q", got)
	}
}
