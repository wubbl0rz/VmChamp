// Package version says which vmchamp this is: a release (its version
// set at build time from the git tag, tools/release.sh) or a
// development build (go build, build.sh), named by its commit.
package version

import (
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
)

// release is this build's release version ("1.4.2"), set by
// tools/release.sh: -ldflags "-X github.com/wubbl0rz/VmChamp/internal/version.release=1.4.2".
// "" is a development build.
var release = ""

// buildInfo is the build's module and VCS info; a var for tests.
var buildInfo = func() *debug.BuildInfo { bi, _ := debug.ReadBuildInfo(); return bi }

// Release is this build's release version without a leading v ("1.4.2"),
// "" for a development build (or a release version that is no semver).
func Release() string {
	v, ok := Parse(release)
	if !ok {
		return ""
	}
	return v.String()
}

// Dev tells a development build: no release version.
func Dev() bool { return Release() == "" }

// String is this vmchamp's version, short and without spaces (a label
// takes it): the release's ("1.4.2"), else "dev" and the commit it was
// built of ("dev-3516242ab12c", "-modified" from a changed tree).
func String() string {
	if r := Release(); r != "" {
		return r
	}
	return devString(buildInfo())
}

// Of is String for the build info bi (a test's): the release's version,
// else "dev-<commit>".
func Of(bi *debug.BuildInfo) string {
	if r := Release(); r != "" {
		return r
	}
	return devString(bi)
}

func devString(bi *debug.BuildInfo) string {
	if bi == nil {
		return "dev"
	}
	rev, modified := "", false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	s := "dev-" + rev[:min(len(rev), 12)]
	if modified {
		s += "-modified"
	}
	return s
}

// V is a semantic version (semver.org): major.minor.patch, an optional
// pre-release ("rc.1"); build metadata (+…) is dropped.
type V struct {
	Major, Minor, Patch int
	Pre                 string
}

// Parse reads a semantic version, with or without a leading v:
// "1.4.2", "v1.4.2", "1.5.0-rc.1", "1.4.2+build.7". ok false: not one
// (a development build's "dev-…" is none).
func Parse(s string) (V, bool) {
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		if !validIdents(s[i+1:], false) {
			return V{}, false
		}
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && !validIdents(pre, true) {
		return V{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return V{}, false
	}
	var n [3]int
	for i, p := range parts {
		x, ok := number(p)
		if !ok {
			return V{}, false
		}
		n[i] = x
	}
	return V{Major: n[0], Minor: n[1], Patch: n[2], Pre: pre}, true
}

// number is a semver numeric identifier: digits, no leading zero.
func number(p string) (int, bool) {
	if p == "" || len(p) > 9 || len(p) > 1 && p[0] == '0' {
		return 0, false
	}
	for _, c := range p {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	x, err := strconv.Atoi(p)
	return x, err == nil
}

// validIdents tells dot-separated identifiers of [0-9A-Za-z-], none
// empty; pre: a numeric one has no leading zero.
func validIdents(s string, pre bool) bool {
	for id := range strings.SplitSeq(s, ".") {
		if id == "" {
			return false
		}
		digits := true
		for _, c := range id {
			switch {
			case c >= '0' && c <= '9':
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '-':
				digits = false
			default:
				return false
			}
		}
		if pre && digits && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

func (v V) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Compare is -1, 0 or 1 as a is older than, as new as or newer than b,
// by semver's precedence: a pre-release is older than its release
// (1.5.0-rc.1 < 1.5.0), its identifiers compared one by one (numbers as
// numbers, below words).
func Compare(a, b V) int {
	for _, d := range [][2]int{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if c := cmpInt(d[0], d[1]); c != 0 {
			return c
		}
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	}
	as, bs := strings.Split(a.Pre, "."), strings.Split(b.Pre, ".")
	for i := 0; i < min(len(as), len(bs)); i++ {
		x, xNum := number(as[i])
		y, yNum := number(bs[i])
		var c int
		switch {
		case xNum && yNum:
			c = cmpInt(x, y)
		case xNum:
			c = -1
		case yNum:
			c = 1
		default:
			c = strings.Compare(as[i], bs[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmpInt(len(as), len(bs))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Upgrade tells whether release r may replace this vmchamp: it is newer
// than this release; any release replaces a development build, which is
// never newer than a release.
func Upgrade(r V) bool {
	own, ok := Parse(release)
	if !ok {
		return true
	}
	return Compare(r, own) > 0
}
