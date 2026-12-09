package guest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// FuzzParseFeature: a feature file (the user's own, or one a fork
// brings) reads or fails, never panics; one that reads, Canonical
// writes so that it reads again, to the same Canonical.
func FuzzParseFeature(f *testing.F) {
	ents, err := os.ReadDir("features")
	if err != nil {
		f.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join("features", e.Name()))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte("summary = \"x\"\npackages.debian = [\"curl\"]\nscript.debian = \"true\"\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		ft, err := ParseFeature("fz", b)
		if err != nil {
			return
		}
		c, err := ft.Canonical()
		if err != nil {
			t.Fatalf("Canonical: %v", err)
		}
		ft2, err := ParseFeature("fz", c)
		if err != nil {
			t.Fatalf("%q reads, its Canonical %q not: %v", b, c, err)
		}
		c2, err := ft2.Canonical()
		if err != nil || !bytes.Equal(c, c2) {
			t.Fatalf("Canonical not stable: %q, %q (%v)", c, c2, err)
		}
	})
}
