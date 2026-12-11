package plan

import (
	"encoding/base64"
	"testing"
)

// FuzzParseLayerInfo: the layer build's output (what ran in the
// builder) reads or fails, never panics; TargetText reads back.
func FuzzParseLayerInfo(f *testing.F) {
	b := base64.StdEncoding.EncodeToString
	f.Add("noise\n" + layerMark + "os-release " + b([]byte("ID=debian\n")) + "\n" + layerMark + "applied " + b([]byte(`{"features":{"go":{"source":"distro"}}}`)) + "\n")
	f.Add(layerMark + "applied " + b([]byte(`{"features":null}`)) + "\n" + layerMark + "os-release =\n")
	f.Add(layerMark + "applied !!\n")
	f.Fuzz(func(t *testing.T, out string) {
		li, err := ParseLayerInfo(out)
		if err != nil {
			return
		}
		if s, ok := ParseTargetText(TargetText(li.OSRelease)); li.OSRelease != "" && (!ok || s != li.OSRelease) {
			t.Fatalf("%q: TargetText reads back as %q", li.OSRelease, s)
		}
		for n, s := range li.Sources {
			if s == "" {
				t.Fatalf("feature %q without a source", n)
			}
		}
	})
}
