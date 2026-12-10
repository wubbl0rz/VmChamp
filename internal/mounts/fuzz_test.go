package mounts

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// FuzzParseList: a mounts list reads or fails, never panics; each entry
// that reads is an absolute clean path, or ~ / ~/ and a clean rest, with
// no "..", no separator, quote, space nor control in it; its target
// lies under HostRoot; FormatList writes what reads again the same.
func FuzzParseList(f *testing.F) {
	for _, s := range []string{
		"~/dotfiles", "/srv/data:rw", "~/a, /b:ro ,~", "~/../etc", "/a/../../etc:rw", "~user/x", "rel/x",
		"/a:rw:rw", "/a b", "/a\"b", "/a\\b", "~//x/./y/", "/", "~", "/a,/a", "/a​", "/a b", "~/a:rw,~/a/",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		es, err := ParseList(v)
		if err != nil {
			return
		}
		for i, e := range es {
			p := e.Path
			if strings.IndexFunc(p, badRune) >= 0 {
				t.Fatalf("%q: path %q has a bad rune", v, p)
			}
			switch {
			case p == "~":
			case strings.HasPrefix(p, "~/"):
				if filepath.Clean("/"+p[2:]) != "/"+p[2:] {
					t.Fatalf("%q: path %q not clean", v, p)
				}
			case filepath.IsAbs(p):
				if filepath.Clean(p) != p {
					t.Fatalf("%q: path %q not clean", v, p)
				}
			default:
				t.Fatalf("%q: path %q neither absolute nor ~", v, p)
			}
			if slices.Contains(strings.Split(p, "/"), "..") {
				t.Fatalf("%q: path %q has ..", v, p)
			}
			if Index(es[:i], p) >= 0 {
				t.Fatalf("%q: %q twice", v, p)
			}
			abs := e.Expand("/home/u")
			if g := Target(abs); g != HostRoot+abs || !strings.HasPrefix(g, HostRoot+"/") {
				t.Fatalf("%q: target %q of %q", v, g, abs)
			}
		}
		out := FormatList(es)
		es2, err := ParseList(out)
		if err != nil || !slices.Equal(es, es2) {
			t.Fatalf("%q: FormatList %q reads as %v (%v), want %v", v, out, es2, err, es)
		}
	})
}
