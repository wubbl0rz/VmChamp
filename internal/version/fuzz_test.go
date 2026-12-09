package version

import "testing"

// FuzzCompare: Parse of String is the same version; Compare is
// antisymmetric and 0 only for the same version (the downgrade guard
// of self upgrade rests on it).
func FuzzCompare(f *testing.F) {
	for _, s := range [][2]string{
		{"1.0.0", "1.0.0-rc.1"}, {"0.1.0-beta.2", "0.1.0-beta.10"}, {"0.1.0-beta", "0.1.0-beta.1"},
		{"v1.2.3+meta", "1.2.3"}, {"1.0.0-alpha.beta", "1.0.0-alpha.1"}, {"999999999.0.0", "1.0.0-0"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		va, oka := Parse(a)
		vb, okb := Parse(b)
		if oka {
			if v, ok := Parse(va.String()); !ok || v != va {
				t.Fatalf("%q = %v reads again as %v, %v", a, va, v, ok)
			}
		}
		if !oka || !okb {
			return
		}
		ab, ba := Compare(va, vb), Compare(vb, va)
		if ab != -ba || ab < -1 || ab > 1 {
			t.Fatalf("Compare(%v, %v) = %d, reversed %d", va, vb, ab, ba)
		}
		if (ab == 0) != (va == vb) {
			t.Fatalf("Compare(%v, %v) = %d", va, vb, ab)
		}
	})
}
