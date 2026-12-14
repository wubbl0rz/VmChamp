package settings

import (
	"bytes"
	"reflect"
	"testing"
)

// FuzzParse: a settings file Parse takes, Format writes so that Parse
// takes it again as the same settings, and Format of that is the same
// file (vmchamp setup rewrites the file every time). The header's dir
// stays one comment line whatever it holds.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"backend = \"vm\"\ncpus = 2\nmemory = 2048\nname = \"web\"\n",
		"backend = \"docker\"\nnetwork = \"filtered\"\nfeatures = [\"node\", \"go\"]\nclipboard = \"quiet\"\n",
		"backend = \"podman\"\ngit_name = \"A \\\"B\\\"\"\ngit_email = \"a@b\"\nsudo = false\nnotify = \"no\"\n",
		"backend = \"vm\"\ncpus = 1\nmemory = 512\ndisk = 20\nnested = true\nballoon = false\nclone = true\nclone_id = \"abcd1234\"\n",
		"backend = \"docker\"\nengine = \"podman\"\nengine_host = \"unix:///run/podman.sock\"\nauth = [\"ssh\"]\n",
	} {
		f.Add([]byte(s), "/work/p")
	}
	f.Add([]byte("backend = \"vm\"\ncpus = 1\nmemory = 1\n"), "/a\nnetwork = \"open\"\n")
	f.Fuzz(func(t *testing.T, b []byte, dir string) {
		s, err := Parse(b)
		if err != nil {
			return
		}
		out := s.Format(dir)
		if first, _, _ := bytes.Cut(out, []byte("\n")); !bytes.HasPrefix(first, []byte("# vmchamp setup for ")) {
			t.Fatalf("header %q", first)
		}
		s2, err := Parse(out)
		if err != nil {
			t.Fatalf("Parse(%q) took it, its Format %q not: %v", b, out, err)
		}
		s.Distro = s.Linux().Name // "" is the first distro, Format names it
		if !reflect.DeepEqual(s2, s) {
			t.Fatalf("Parse(%q) = %+v, Parse(Format) = %+v", b, *s, *s2)
		}
		if out2 := s2.Format(dir); !bytes.Equal(out, out2) {
			t.Fatalf("Format not stable:\n%s\n%s", out, out2)
		}
	})
}
