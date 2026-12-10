package main

import (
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
