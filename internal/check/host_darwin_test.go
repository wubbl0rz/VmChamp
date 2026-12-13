package check

import (
	"errors"
	"strings"
	"testing"
)

// hvfItem never warns: there is nothing to change on a Mac, and it names
// nothing of Linux.
func TestHVFItem(t *testing.T) {
	const lack = "the vm backend does not run on macOS yet"
	for _, c := range []struct {
		name          string
		ok            bool
		err           error
		lack          string
		status        Status
		brief, detail string
	}{
		{"vms run", true, nil, "", OK, "hvf", ""},
		{"no backend yet", true, nil, lack, Info, "hvf · " + lack, ""},
		{"not supported", false, nil, "", Info, "none", "only be containers"},
		{"not told", false, errors.New("operation not permitted"), "", Info, "unknown", "operation not permitted"},
	} {
		it := hvfItem(c.ok, c.err, c.lack)
		if it.Status != c.status || it.Brief != c.brief || !strings.Contains(it.Detail, c.detail) {
			t.Errorf("%s: %+v", c.name, it)
		}
	}
}

// Nothing that only Linux can fix: no /dev/kvm, firmware, modules, QEMU or
// Landlock.
func TestHostDarwin(t *testing.T) {
	for _, it := range Host(&Env{Verbose: true}).Items {
		all := strings.ToLower(it.Label + " " + it.Brief + " " + it.Detail + " " + it.Hint)
		for _, w := range []string{"kvm", "modprobe", "vt-x", "qemu", "virtiofsd", "landlock", "systemctl"} {
			if strings.Contains(all, w) {
				t.Errorf("%s in %+v", w, it)
			}
		}
	}
}

func TestLinuxBinItem(t *testing.T) {
	if it := linuxBinItem(false); it.Status != Warn || !strings.Contains(it.Hint, "build.sh") {
		t.Errorf("none: %+v", it)
	}
	if it := linuxBinItem(true); it.Status != OK || it.Detail != "" {
		t.Errorf("built in: %+v", it)
	}
}
