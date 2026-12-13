package settings

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/mounts"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// FuzzParseLists: the list keys (mounts, devices, features) of a
// settings file that reads hold what their own parsers take, so start
// and the setup form read them again the same; the round trip of
// FuzzParse holds with them too.
func FuzzParseLists(f *testing.F) {
	for _, s := range []string{
		"backend = \"docker\"\nmounts = [\"~/dotfiles\", \"/srv/data:rw\"]\n",
		"backend = \"docker\"\nmounts = \"~/a,/b:ro\"\ndevices = [\"0fcf:1009\", \"0403:6010:FT1\"]\n",
		"backend = \"podman\"\ndevices = \"0fcf:1009 0fcf:1009\"\nfeatures = \"node,go\"\n",
		"backend = \"docker\"\nmounts = [\"~/../etc\"]\n",
		"backend = \"docker\"\nmounts = [\"/a,/b\", \"/c\"]\n",
		"backend = \"docker\"\ndevices = [\"0fcf:1009:a,0403:6010\"]\n",
		"backend = \"docker\"\nnetwork = \"internet-until-stop\"\n",
		"backend = \"docker\"\nfeatures = [\"node\", \"../x\"]\n",
		"backend = \"vm\"\ncpus = 1\nmemory = 512\nmounts = [\"~\"]\ndevices = []\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := Parse(b)
		if err != nil {
			return
		}
		es, err := mounts.ParseList(s.Mounts)
		if err != nil || mounts.FormatList(es) != s.Mounts {
			t.Fatalf("%q: mounts %q: %v", b, s.Mounts, err)
		}
		ds, err := usb.ParseList(s.Devices)
		if err != nil || usb.FormatList(ds) != s.Devices {
			t.Fatalf("%q: devices %q: %v", b, s.Devices, err)
		}
		if s.Features != "" {
			fs, err := ParseFeatures(s.Features)
			if err != nil {
				t.Fatalf("%q: features %q: %v", b, s.Features, err)
			}
			for _, n := range fs {
				if strings.ContainsAny(n, "/\\ \n") {
					t.Fatalf("%q: feature %q", b, n)
				}
			}
		}
		if s.NetworkUntilStop != "" {
			t.Fatalf("%q: until-stop %q read from a file", b, s.NetworkUntilStop)
		}
		out := s.Format("/work/p")
		s2, err := Parse(out)
		if err != nil {
			t.Fatalf("%q reads, its Format %q not: %v", b, out, err)
		}
		s.Distro = s.Linux().Name
		if !reflect.DeepEqual(s2, s) {
			t.Fatalf("Parse(%q) = %+v, Parse(Format) = %+v", b, *s, *s2)
		}
	})
}

// FuzzParseUntilStop: only internet and all ever come back as a mode
// until stop.
func FuzzParseUntilStop(f *testing.F) {
	for _, s := range []string{"internet-until-stop", "ALL-until-stop ", "open-until-stop", "-until-stop", "internet"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		mode, ok := ParseUntilStop(v)
		if ok && !slices.Contains(UntilStopModes, mode) {
			t.Fatalf("%q: %q", v, mode)
		}
	})
}

// FuzzRekeyed: the settings a fork brings, rekeyed for whatever
// directory and name: a file that read before reads after, with the
// same settings but the name (set if it had none), and its header is
// one comment line.
func FuzzRekeyed(f *testing.F) {
	f.Add([]byte("# vmchamp setup for /a; change it with: vmchamp setup\nbackend = \"docker\"\n"), "/b", "web")
	f.Add([]byte("backend = \"docker\"\nname = \"x\"\n"), "/b\nnetwork = \"open\"", "w\"eb")
	f.Add([]byte("# vmchamp setup for /a\r\nbackend = \"docker\"\n"), "/b", "")
	f.Fuzz(func(t *testing.T, b []byte, dir, name string) {
		s, err := Parse(b)
		if err != nil || name != "" && !project.ValidName(name) {
			return // fork checks the name first (fork.Check)
		}
		out := Rekeyed(b, dir, name)
		first, _, _ := bytes.Cut(out, []byte("\n"))
		if !bytes.HasPrefix(first, []byte("# ")) {
			t.Fatalf("header %q", first)
		}
		s2, err := Parse(out)
		if err != nil {
			t.Fatalf("Rekeyed(%q, %q, %q) = %q: %v", b, dir, name, out, err)
		}
		if s.Name == "" {
			s.Name = name
		}
		if !reflect.DeepEqual(s2, s) {
			t.Fatalf("Rekeyed(%q, %q, %q) = %q: %+v, was %+v", b, dir, name, out, *s2, *s)
		}
	})
}
