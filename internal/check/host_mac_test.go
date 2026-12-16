package check

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// macItems: no Linux rows; the system line and the header say macOS,
// the chip and the hypervisor; without one a warning.
func TestMacItems(t *testing.T) {
	h := macHost{version: "27.2.1", chip: "Apple M4", mem: 16 << 30, hv: 1}
	items := macItems(h)
	for _, it := range items {
		switch it.Label {
		case "/dev/kvm", "nested virt", "kernel", "landlock", "qemu", "virtiofsd", "ping_group_range", "virtiofsd sandbox", "AppArmor":
			t.Errorf("a Linux row on macOS: %+v", it)
		}
		if it.Status == Warn || it.Status == Fail {
			t.Errorf("a problem on a good Mac: %+v", it)
		}
	}
	secs := []Section{{Title: "host", Items: items}}
	blocks := Blocks(secs)
	if len(blocks) != 1 || blocks[0].Title != "host" || len(blocks[0].Lines) != 2 {
		t.Fatalf("blocks: %+v", blocks)
	}
	want := runtime.GOOS + "/" + runtime.GOARCH + " · macOS 27.2.1 · Apple M4 · " + cpusItem().Brief + " · 16.0 GiB"
	if l := blocks[0].Lines[0]; l.Key != "system" || l.Value() != want {
		t.Errorf("system line %q: %q, want %q", l.Key, l.Value(), want)
	}
	if l := blocks[0].Lines[1]; l.Key != VirtLabel || l.Value() != "hypervisor, machines are containers so far" {
		t.Errorf("virtualization line: %+v", l)
	}
	if b := Brief(secs, VirtLabel); b != "hypervisor, machines are containers so far" {
		t.Errorf("header brief: %q", b)
	}

	none := macItems(macHost{hv: 0})
	virt := none[len(none)-1]
	if virt.Status != Warn || virt.Brief != "" || !strings.Contains(virt.Detail, "no hypervisor here") || !strings.HasSuffix(virt.Detail, "kern.hv_support 0") || virt.Hint == "" {
		t.Errorf("no hypervisor: %+v", virt)
	}
	for _, it := range none {
		if it.Label == "macos" || it.Label == "chip" || it.Label == "memory" && it.Brief != "" {
			t.Errorf("unknown values make rows: %+v", it)
		}
	}
	unread := macItems(macHost{hvErr: errors.New("no such sysctl")})
	if v := unread[len(unread)-1]; v.Status != Info || v.Brief != "" || v.Hint != "" {
		t.Errorf("unreadable: %+v", v)
	}
}
