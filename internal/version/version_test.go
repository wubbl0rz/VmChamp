package version

import (
	"runtime/debug"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]V{
		"1.4.2":           {1, 4, 2, ""},
		"v1.4.2":          {1, 4, 2, ""},
		"0.0.1":           {0, 0, 1, ""},
		"1.5.0-rc.1":      {1, 5, 0, "rc.1"},
		"1.4.2+build.7":   {1, 4, 2, ""},
		"2.0.0-beta+exp1": {2, 0, 0, "beta"},
		"10.20.30":        {10, 20, 30, ""},
	} {
		if got, ok := Parse(in); !ok || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "dev", "dev-3516242ab12c", "1.4", "1.4.2.1", "01.4.2", "1.4.x", "1.4.2-", "1.4.2-rc..1", "1.4.2-01", "1.4.2+", "v", "1.4.2 ", "-1.4.2", "1.4.2-ü"} {
		if v, ok := Parse(in); ok {
			t.Errorf("Parse(%q) = %+v, want none", in, v)
		}
	}
}

// semver.org's example order, and more.
func TestCompare(t *testing.T) {
	order := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "2.0.0"}
	for i, a := range order {
		for j, b := range order {
			va, _ := Parse(a)
			vb, _ := Parse(b)
			want := cmpInt(i, j)
			if got := Compare(va, vb); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", a, b, got, want)
			}
		}
	}
	a, _ := Parse("1.4.2+one")
	b, _ := Parse("v1.4.2+two")
	if Compare(a, b) != 0 {
		t.Error("build metadata must not count")
	}
}

// A release upgrades only to a newer one; a development build to any
// release.
func TestUpgrade(t *testing.T) {
	defer func(r string) { release = r }(release)
	v := func(s string) V { x, _ := Parse(s); return x }
	release = ""
	if !Dev() || !Upgrade(v("0.0.1")) {
		t.Error("a development build must take any release")
	}
	release = "v1.2.0"
	if Dev() || Release() != "1.2.0" || String() != "1.2.0" {
		t.Errorf("release: Dev %v, Release %q, String %q", Dev(), Release(), String())
	}
	for s, want := range map[string]bool{"1.2.1": true, "1.3.0": true, "2.0.0": true, "1.2.0": false, "1.1.9": false, "1.2.0-rc.1": false, "1.3.0-rc.1": true} {
		if got := Upgrade(v(s)); got != want {
			t.Errorf("1.2.0 → %s: %v, want %v", s, got, want)
		}
	}
	release = "nonsense"
	if !Dev() {
		t.Error("a release version that is no semver is a development build")
	}
}

func TestDevString(t *testing.T) {
	bi := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "3516242ab12c0123456789"}, {Key: "vcs.modified", Value: "true"}}}
	if got := devString(bi); got != "dev-3516242ab12c-modified" {
		t.Errorf("devString = %q", got)
	}
	bi.Settings = bi.Settings[:1]
	if got := devString(bi); got != "dev-3516242ab12c" {
		t.Errorf("devString = %q", got)
	}
	if devString(nil) != "dev" || devString(&debug.BuildInfo{}) != "dev" {
		t.Error("no VCS info: dev")
	}
	defer func(r string, b func() *debug.BuildInfo) { release, buildInfo = r, b }(release, buildInfo)
	release, buildInfo = "", func() *debug.BuildInfo { return bi }
	if String() != "dev-3516242ab12c" {
		t.Errorf("String = %q", String())
	}
}
