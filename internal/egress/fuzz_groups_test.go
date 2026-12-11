package egress

import (
	"slices"
	"testing"
)

// FuzzParseGroups: a groups file (the global one, a feature's) reads or
// has errors, never panics; one without errors, written by FormatGroups
// (vmchamp filter groups rewrites it so), reads again as the same groups
// without errors, and FormatGroups of that is the same text.
func FuzzParseGroups(f *testing.F) {
	for _, s := range []string{
		"group @office\n include 10.10.0.0/16\n exclude 10.10.5.0/24\n",
		"group @p\n include 80\n include 8000-8100\n exclude 8050\n",
		"group @debian\n  include deb.debian.org\n  include *.debian.org # mirrors\n\ngroup @x\n include 1.2.3.4\n",
		"group @a\n include @b\ngroup @b\n include example.com\n",
		"group @Up\n include EXAMPLE.com\n",
		"allow ip/tcp @office:22\ngroup @o\n include 1.1.1.1\n",
		"group @n\n include *\n",
		"group @lan\n include 1.2.3.4\n",
		"group @e\n exclude 1.2.3.4\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		gs, errs := ParseGroups([]byte(src), OriginGlobal)
		if len(errs) > 0 {
			return
		}
		out := FormatGroups(gs)
		gs2, errs := ParseGroups([]byte(out), OriginGlobal)
		if len(errs) > 0 {
			t.Fatalf("%q read, its FormatGroups %q not: %v", src, out, errs)
		}
		if len(gs2) != len(gs) {
			t.Fatalf("%q: %d groups, again %d", src, len(gs), len(gs2))
		}
		for i := range gs {
			a, b := gs[i], gs2[i]
			if a.Name != b.Name || a.Kind != b.Kind || a.Broken != b.Broken || !slices.Equal(a.Include, b.Include) || !slices.Equal(a.Exclude, b.Exclude) {
				t.Fatalf("%q: %+v, again %+v", src, a, b)
			}
		}
		if out2 := FormatGroups(gs2); out2 != out {
			t.Fatalf("FormatGroups not stable:\n%s\n%s", out, out2)
		}
	})
}
