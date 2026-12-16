package settings

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// alma8 is refused as a vm on a Mac only: not as a container, not elsewhere.
func TestDistroMisfit(t *testing.T) {
	for _, c := range []struct {
		backend, distro, goos, arch string
		bad                         bool
	}{
		{engine.BackendVM, "alma8", "darwin", "arm64", true},
		{engine.BackendVM, "alma8", "linux", "arm64", false},
		{engine.BackendVM, "alma9", "darwin", "arm64", false},
		{engine.BackendVM, "", "darwin", "arm64", false},
		{engine.BackendContainer, "alma8", "darwin", "arm64", false},
	} {
		err := (&Settings{Backend: c.backend, Distro: c.distro}).distroMisfit(c.goos, c.arch)
		if (err != nil) != c.bad || c.bad && !strings.Contains(err.Error(), "64K memory pages") {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
