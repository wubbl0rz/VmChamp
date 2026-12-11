package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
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

// A machine that writes a dir on a mount's way swaps it for a symlink to
// another host dir: the next start refuses the mount (security audit
// MNT-1), the project's and a global one; rm and add again take the new
// place.
func TestResolveMountsRelinkRefused(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	oldGlobal := globalMounts
	t.Cleanup(func() { globalMounts = oldGlobal })
	shared, gdir, other := filepath.Join(root, "A", "shared"), filepath.Join(root, "A", "g"), filepath.Join(root, "other")
	for _, d := range []string{shared, gdir, other, filepath.Join(root, "proj")} {
		os.MkdirAll(d, 0o755)
	}
	p := project.At(filepath.Join(root, "proj"))
	globalMounts = []mounts.Entry{{Path: gdir}}
	s := &settings.Settings{Mounts: shared + ":rw"}
	if _, err := resolveMounts(p, s); err != nil {
		t.Fatal(err)
	}
	relink := func(dir string) {
		t.Helper()
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, dir); err != nil {
			t.Fatal(err)
		}
	}
	relink(shared)
	_, err := resolveMounts(p, s)
	if err == nil || !strings.Contains(err.Error(), "now leads to "+other) || !strings.Contains(err.Error(), "vmchamp mounts rm -m") {
		t.Fatalf("relinked: %v", err)
	}
	// rm and add again: the new place is the record.
	reals := map[string]string{}
	have := s.MountEntries()
	env, _ := mounts.EnvOf(p)
	ctx := context.Background()
	if _, err := changeMounts(ctx, io.Discard, "p", &have, globalMounts, false, have, env, true, reals, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := changeMounts(ctx, io.Discard, "p", &have, globalMounts, true, []mounts.Entry{{Path: shared, RW: true}}, env, true, reals, nil); err != nil {
		t.Fatal(err)
	}
	rpath, _ := p.MountsFile()
	if err := saveReals(rpath, reals); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveMounts(p, s); err != nil {
		t.Errorf("added again: %v", err)
	}
	// A global one.
	relink(gdir)
	if _, err := resolveMounts(p, s); err == nil || !strings.Contains(err.Error(), "mounts rm --global "+gdir) {
		t.Errorf("global relinked: %v", err)
	}
}

// rm of a dir that is no mount, or of a project without settings, is
// "nothing removed" (exit 0), not an error.
func TestMountsRmNothing(t *testing.T) {
	var b strings.Builder
	have := []mounts.Entry{{Path: "/data"}}
	changed, err := changeMounts(context.Background(), &b, "p", &have, nil, false, []mounts.Entry{{Path: "/nope"}}, mounts.Env{}, true, map[string]string{}, nil)
	if err != nil || changed || len(have) != 1 || b.String() != "p  nothing removed · no mount /nope\n" {
		t.Errorf("rm /nope: %v %v %v %q", changed, err, have, b.String())
	}
	dir := t.TempDir()
	out, errOut, code := runMain(t, "mounts", "rm", "-m", dir, "/data")
	if code != 0 || !strings.Contains(out, "nothing removed · no mounts yet") {
		t.Errorf("rm without settings: exit %d, %q, %q", code, out, errOut)
	}
	if _, errOut, code := runMain(t, "mounts", "add", "-m", dir, dir); code == 0 || !strings.Contains(errOut, "has no settings yet") {
		t.Errorf("add without settings: exit %d, %q", code, errOut)
	}
}

// add asks about a dir a machine writes on the way of (another
// project's dir, a rw mount).
func TestWrittenBy(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "A")
	os.MkdirAll(filepath.Join(a, "shared"), 0o755)
	os.MkdirAll(filepath.Join(root, "B"), 0o755)
	trees := []mountTree{{filepath.Join(root, "gone"), "gone"}, {a, "the project directory of the machine a"}}
	if w := writtenBy(filepath.Join(a, "shared"), trees); !strings.Contains(w, "the machine a") {
		t.Errorf("in A: %q", w)
	}
	if w := writtenBy(filepath.Join(root, "B"), trees); w != "" {
		t.Errorf("B: %q", w)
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
