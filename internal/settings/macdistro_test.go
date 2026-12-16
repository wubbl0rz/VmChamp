package settings

import (
	"strings"
	"testing"
)

// Arch and CachyOS have no arm64 image (a Mac): refused with why, not as
// unknown names.
func TestDistroNamedArch(t *testing.T) {
	for _, name := range []string{"arch", "cachyos"} {
		_, err := distroNamedOn(name, "arm64")
		if err == nil || !strings.Contains(err.Error(), name+" has no image for arm64 (only amd64)") {
			t.Errorf("%s on arm64: %v", name, err)
		}
		if _, err := distroNamedOn(name, "amd64"); err != nil {
			t.Errorf("%s on amd64: %v", name, err)
		}
	}
	if _, err := distroNamedOn("debian", "arm64"); err != nil {
		t.Errorf("debian on arm64: %v", err)
	}
	if _, err := distroNamedOn("gentoo", "arm64"); err == nil || !strings.Contains(err.Error(), "is not one of the Linuxes") {
		t.Errorf("unknown: %v", err)
	}
}
