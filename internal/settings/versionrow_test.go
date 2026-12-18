package settings

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// On a Mac, alma8 as a vm is grey on the version row with what works
// instead (container); as a container, or on Linux, it is a version as
// any. Saving still refuses it (SaveMisfit, DistroMisfit).
func TestVersionRowMacAlma8(t *testing.T) {
	defer func(o, a string) { hostOS, hostArch = o, a }(hostOS, hostArch)
	h := Host{CPUs: 16, MemMiB: 32768, GitName: "A", GitEmail: "a@b"}
	for _, c := range []struct {
		goos, backend, distro string
		note, unusable        string
	}{
		{"darwin", engine.BackendVM, "alma8", "container only here", "alma8: container only here"},
		{"darwin", engine.BackendContainer, "alma8", "", ""},
		{"darwin", engine.BackendVM, "alma9", "", ""},
		{"linux", engine.BackendVM, "alma8", "", ""},
	} {
		hostOS, hostArch = c.goos, "arm64"
		s := Proposal(Defaults(h), h)
		s.Backend, s.Distro = c.backend, c.distro
		r := rowNamed(Rows(&s, h), "version")
		if n, u := r.Note(), r.Unusable(); n != c.note || u != c.unusable {
			t.Errorf("%+v: note %q, unusable %q", c, n, u)
		}
		if err := s.SaveMisfit(h); (err != nil) != (c.unusable != "") {
			t.Errorf("%+v: save %v", c, err)
		}
	}
}
